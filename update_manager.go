package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	updateJobDownloading = "downloading"
	updateJobVerifying   = "verifying"
	updateJobApplying    = "applying"
	updateJobRestarting  = "restarting"
	updateJobDone        = "done"
	updateJobError       = "error"
	updateJobIdle        = "idle"
)

var errUpdateJobActive = errors.New("an update is already in progress")

// UpdateJob is the single in-flight update operation exposed to the dashboard.
type UpdateJob struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Progress   int    `json:"progress"`
	Bytes      int64  `json:"bytes"`
	Total      int64  `json:"total"`
	Message    string `json:"message,omitempty"`
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// UpdateManager downloads and applies one update at a time. It is deliberately
// conservative: the cached status decides whether self-update is allowed, and
// every downloaded asset is checksum-verified before it can be applied.
type UpdateManager struct {
	app        *App
	httpClient *http.Client
	exitFunc   func(int)

	mu     sync.Mutex
	active bool
	job    UpdateJob
}

func NewUpdateManager(app *App) *UpdateManager {
	return &UpdateManager{
		app:        app,
		httpClient: &http.Client{Timeout: 30 * time.Minute},
		exitFunc:   os.Exit,
	}
}

// Current returns the latest job. A manager that has never run reports idle.
func (m *UpdateManager) Current() UpdateJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.job
	if strings.TrimSpace(job.Status) == "" {
		job.Status = updateJobIdle
	}
	return job
}

func (m *UpdateManager) IsActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// Start begins a download/install job. It returns errUpdateJobActive if any
// job is already running.
func (m *UpdateManager) Start(restart bool) (UpdateJob, error) {
	m.mu.Lock()
	if m.active {
		m.mu.Unlock()
		return UpdateJob{Status: updateJobIdle}, errUpdateJobActive
	}
	m.mu.Unlock()

	status := m.app.cachedUpdateStatus()
	if !status.CanSelfUpdate || strings.TrimSpace(status.DownloadURL) == "" {
		reason := strings.TrimSpace(status.InstallReason)
		if reason == "" {
			reason = "This installation cannot update itself."
		}
		return UpdateJob{Status: updateJobIdle}, errors.New(reason)
	}
	if strings.TrimSpace(status.AssetSHA256) == "" {
		return UpdateJob{Status: updateJobIdle}, errors.New("the update has no SHA-256 checksum")
	}
	target := inspectInstallTarget()
	if target.Mode != installModeInPlace && target.Mode != installModeAppImage && target.Mode != installModeAppBundle {
		reason := strings.TrimSpace(target.Reason)
		if reason == "" {
			reason = "This installation cannot update itself."
		}
		return UpdateJob{Status: updateJobIdle}, errors.New(reason)
	}

	m.mu.Lock()
	if m.active {
		m.mu.Unlock()
		return UpdateJob{Status: updateJobIdle}, errUpdateJobActive
	}
	now := time.Now().UTC().Format(time.RFC3339)
	job := UpdateJob{
		ID:        newID(),
		Status:    updateJobDownloading,
		Message:   "Downloading " + status.AssetName,
		StartedAt: now,
		Total:     status.AssetSize,
	}
	m.active = true
	m.job = job
	m.mu.Unlock()
	m.app.storeInstallJob(job)

	go m.run(job.ID, status, target, restart)
	return job, nil
}

func (m *UpdateManager) run(id string, status UpdateStatus, target installTarget, restart bool) {
	workDir := ""
	keepWorkDir := false
	defer func() {
		if workDir != "" && !keepWorkDir {
			_ = os.RemoveAll(workDir)
		}
	}()

	workDir, err := os.MkdirTemp(filepath.Dir(target.Target), ".twitch-live-update-")
	if err != nil {
		m.fail(id, "Could not create a temporary folder next to the app: "+err.Error())
		return
	}

	downloadPath := filepath.Join(workDir, "download")
	m.setJob(id, func(job *UpdateJob) {
		job.Status = updateJobDownloading
		job.Message = "Downloading " + status.AssetName
		job.Bytes = 0
		job.Total = status.AssetSize
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	err = downloadFile(ctx, m.httpClient, status.DownloadURL, downloadPath, status.AssetSize, func(bytes, total int64) {
		m.setJob(id, func(job *UpdateJob) {
			job.Bytes = bytes
			job.Total = total
			job.Progress = progressPercent(bytes, total)
		})
	})
	if err != nil {
		m.fail(id, "Download failed: "+err.Error())
		return
	}

	m.setJob(id, func(job *UpdateJob) {
		job.Status = updateJobVerifying
		job.Progress = 100
		job.Message = "Verifying the download"
	})
	if err := verifyFileSHA256(downloadPath, status.AssetSHA256); err != nil {
		m.fail(id, err.Error())
		return
	}

	prepared, err := prepareUpdatePayload(status.AssetName, downloadPath, workDir, target, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		m.fail(id, "Could not prepare the update: "+err.Error())
		return
	}
	if prepared.Binary != "" {
		if err := os.Chmod(prepared.Binary, 0o755); err != nil {
			m.fail(id, "Could not make the new version executable: "+err.Error())
			return
		}
		m.setJob(id, func(job *UpdateJob) { job.Message = "Testing the new version" })
		if err := preflightBinary(prepared.Binary); err != nil {
			m.fail(id, err.Error())
			return
		}
	}

	m.setJob(id, func(job *UpdateJob) {
		job.Status = updateJobApplying
		job.Message = "Installing the update"
	})
	result, err := applyUpdatePlan(updatePlan{
		Mode:      target.Mode,
		Target:    target.Target,
		NewBinary: prepared.Binary,
		NewBundle: prepared.Bundle,
		WorkDir:   workDir,
		Restart:   restart,
		Args:      os.Args[1:],
	})
	if err != nil {
		m.fail(id, "Could not install the update: "+err.Error())
		return
	}
	keepWorkDir = result.KeepWorkDir

	if result.NeedsExit && restart {
		m.setJob(id, func(job *UpdateJob) {
			job.Status = updateJobRestarting
			job.Message = firstNonEmpty(result.Message, "Restarting the app")
		})
		if !result.HandlesRelaunch {
			restartPath := target.Executable
			if target.Mode == installModeAppImage {
				restartPath = target.Target
			}
			if err := startRestartedProcess(restartPath, os.Args[1:]); err != nil {
				m.fail(id, "The update was installed, but the app could not restart: "+err.Error())
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
		m.finish(id, updateJobDone, firstNonEmpty(result.Message, "Restarting the app"))
		m.exitFunc(0)
		return
	}

	message := result.Message
	if message == "" {
		message = "Update installed. Restart the app to use the new version."
	}
	m.finish(id, updateJobDone, message)
}

func (m *UpdateManager) setJob(id string, mutate func(*UpdateJob)) {
	m.mu.Lock()
	if m.job.ID != id {
		m.mu.Unlock()
		return
	}
	mutate(&m.job)
	job := m.job
	m.mu.Unlock()
	m.app.storeInstallJob(job)
}

func (m *UpdateManager) fail(id, message string) {
	m.mu.Lock()
	if m.job.ID != id {
		m.mu.Unlock()
		return
	}
	m.job.Status = updateJobError
	m.job.Error = message
	m.job.Message = "Update failed"
	m.job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	m.active = false
	job := m.job
	m.mu.Unlock()
	m.app.storeInstallJob(job)
}

func (m *UpdateManager) finish(id, state, message string) {
	m.mu.Lock()
	if m.job.ID != id {
		m.mu.Unlock()
		return
	}
	m.job.Status = state
	m.job.Message = message
	m.job.Progress = 100
	m.job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	m.active = false
	job := m.job
	m.mu.Unlock()
	m.app.storeInstallJob(job)
}

func (p *progressWriter) Write(data []byte) (int, error) {
	written, err := p.writer.Write(data)
	p.written += int64(written)
	if p.onWrite != nil {
		p.onWrite(p.written, p.total)
	}
	return written, err
}

func progressPercent(written, total int64) int {
	if total <= 0 {
		return 0
	}
	if written >= total {
		return 100
	}
	percent := int(written * 100 / total)
	if percent < 0 {
		return 0
	}
	if percent > 99 {
		return 99
	}
	return percent
}
