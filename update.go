package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"
)

const updateCheckInterval = 24 * time.Hour

const updateManifestAssetName = "update-manifest.json"
const updateManifestSignatureName = "update-manifest.json.sig"
const updateChecksumsAssetName = "SHA256SUMS.txt"

var (
	updateAPIURL     = "https://api.github.com/repos/ausbitbank/twitch-live-notifier/releases/latest"
	updateHTTPClient = &http.Client{Timeout: 10 * time.Second}
)

const (
	installModeInPlace     = "in_place"
	installModeAppBundle   = "app_bundle"
	installModeAppImage    = "appimage"
	installModeGuided      = "guided"
	installModeUnsupported = "unsupported"
)

// UpdateStatus is the cached result of the latest GitHub release check.
type UpdateStatus struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url,omitempty"`
	DownloadURL     string `json:"download_url,omitempty"`
	ReleaseNotes    string `json:"release_notes,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	CheckedAt       string `json:"checked_at,omitempty"`
	Error           string `json:"error,omitempty"`
	Disabled        bool   `json:"disabled,omitempty"`

	AssetName     string     `json:"asset_name,omitempty"`
	AssetSize     int64      `json:"asset_size,omitempty"`
	AssetSHA256   string     `json:"asset_sha256,omitempty"`
	CanSelfUpdate bool       `json:"can_self_update"`
	InstallMode   string     `json:"install_mode,omitempty"`
	InstallReason string     `json:"install_reason,omitempty"`
	InstallJob    *UpdateJob `json:"install_job,omitempty"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	HTMLURL     string        `json:"html_url"`
	PublishedAt string        `json:"published_at"`
	Body        string        `json:"body"`
	Assets      []githubAsset `json:"assets"`
}

// updateManifest is the optional release asset that describes every supported
// platform so the updater does not have to guess from release asset names.
type updateManifest struct {
	Version     string                         `json:"version"`
	PublishedAt string                         `json:"published_at"`
	Assets      map[string]updateManifestAsset `json:"assets"`
}

type updateManifestAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// updateAsset is the resolved download chosen for this machine.
type updateAsset struct {
	Name   string
	URL    string
	SHA256 string
	Size   int64
}

// installTarget describes where and how this copy of the app can be updated.
type installTarget struct {
	Executable string
	Target     string
	Mode       string
	Reason     string
	Writable   bool
}

func (a *App) updateChecksEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return !a.cfg.Settings.DisableUpdateCheck
}

func (a *App) cachedUpdateStatus() UpdateStatus {
	a.mu.RLock()
	status := a.updateStatus
	manager := a.updates
	a.mu.RUnlock()
	if status.CurrentVersion == "" {
		status.CurrentVersion = Version
	}
	if manager != nil {
		if job := manager.Current(); job.ID != "" || job.Status != updateJobIdle {
			status.InstallJob = &job
		}
	}
	return status
}

// CheckForUpdates asks GitHub for the latest published release. It is safe to
// call from the monitor loop or a manual Settings action.
func (a *App) CheckForUpdates(ctx context.Context) UpdateStatus {
	status := UpdateStatus{CurrentVersion: Version}
	if !a.updateChecksEnabled() {
		status.Disabled = true
		return a.finishUpdateStatus(status)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, updateAPIURL, nil)
	if err != nil {
		status.Error = "could not build the update request"
		return a.finishUpdateStatus(status)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", appName+"/"+Version)

	response, err := updateHTTPClient.Do(req)
	if err != nil {
		status.Error = "could not reach GitHub: " + networkErrorText(err)
		return a.finishUpdateStatus(status)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK {
		status.Error = fmt.Sprintf("GitHub returned HTTP %d", response.StatusCode)
		return a.finishUpdateStatus(status)
	}

	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		status.Error = "GitHub returned an invalid release response"
		return a.finishUpdateStatus(status)
	}
	latest := strings.TrimSpace(release.TagName)
	if latest == "" {
		status.Error = "the latest GitHub release has no tag"
		return a.finishUpdateStatus(status)
	}

	status.LatestVersion = strings.TrimPrefix(latest, "v")
	status.ReleaseURL = release.HTMLURL
	status.ReleaseNotes = truncateText(strings.TrimSpace(release.Body), 12000)
	status.PublishedAt = release.PublishedAt
	status.UpdateAvailable = compareVersions(status.LatestVersion, Version) > 0

	target := inspectInstallTarget()
	status.InstallMode = target.Mode
	status.InstallReason = target.Reason
	asset, assetErr := resolveReleaseUpdateAsset(ctx, release, target, runtime.GOOS, runtime.GOARCH)
	if assetErr != nil {
		status.InstallMode = target.Mode
		status.InstallReason = "The update could not be verified: " + assetErr.Error()
		status.DownloadURL = status.ReleaseURL
		status.CanSelfUpdate = false
		return a.finishUpdateStatus(status)
	}
	applyUpdateAssetStatus(&status, target, asset)
	if status.DownloadURL == "" {
		status.DownloadURL = status.ReleaseURL
	}
	return a.finishUpdateStatus(status)
}

// resolveReleaseUpdateAsset prefers update-manifest.json and falls back to the
// release assets plus SHA256SUMS.txt.
func resolveReleaseUpdateAsset(ctx context.Context, release githubRelease, target installTarget, goos, goarch string) (updateAsset, error) {
	// When a signing key is pinned and this install can actually self-update,
	// trust only the signed manifest. Falling back to unsigned checksums would
	// let an attacker replace both the asset and SHA256SUMS.txt while bypassing
	// the pinned key.
	if updateSignatureRequired() && target.Mode != installModeGuided && target.Mode != installModeUnsupported {
		manifestAsset, ok := findReleaseAsset(release, updateManifestAssetName)
		if !ok {
			return updateAsset{}, errors.New("this release has no signed update manifest")
		}
		manifest, err := fetchUpdateManifest(ctx, release, manifestAsset)
		if err != nil {
			return updateAsset{}, err
		}
		candidate, ok := manifestAssetForMode(manifest, goos, goarch, target.Mode)
		if !ok {
			return updateAsset{}, errors.New("the signed update manifest has no asset for this platform")
		}
		if !assetCompatible(target.Mode, candidate.Name) {
			return updateAsset{}, errors.New("the signed update manifest asset cannot be installed automatically")
		}
		asset := updateAsset{
			Name:   candidate.Name,
			URL:    candidate.URL,
			SHA256: strings.ToLower(strings.TrimSpace(candidate.SHA256)),
			Size:   candidate.Size,
		}
		if asset.SHA256 == "" {
			return updateAsset{}, errors.New("the signed update manifest asset has no SHA-256 checksum")
		}
		if asset.Size == 0 {
			if match, ok := findReleaseAsset(release, asset.Name); ok {
				asset.Size = match.Size
			}
		}
		return asset, nil
	}

	var manifest *updateManifest
	if asset, ok := findReleaseAsset(release, updateManifestAssetName); ok {
		if parsed, err := fetchUpdateManifest(ctx, release, asset); err == nil {
			manifest = parsed
		}
	}
	var sums map[string]string
	if manifest == nil || manifestNeedsChecksums(manifest, goos, goarch, target.Mode) {
		sums = fetchReleaseChecksums(ctx, release)
	}
	asset := resolveUpdateAsset(release, manifest, goos, goarch, target.Mode, sums)
	if asset.Size == 0 {
		if match, ok := findReleaseAsset(release, asset.Name); ok {
			asset.Size = match.Size
		}
	}
	return asset, nil
}

func applyUpdateAssetStatus(status *UpdateStatus, target installTarget, asset updateAsset) {
	status.AssetName = asset.Name
	status.AssetSize = asset.Size
	status.AssetSHA256 = strings.ToLower(strings.TrimSpace(asset.SHA256))
	status.CanSelfUpdate = false
	status.InstallMode = target.Mode
	status.InstallReason = target.Reason

	if target.Mode == installModeGuided || target.Mode == installModeUnsupported {
		if strings.TrimSpace(status.InstallReason) == "" {
			status.InstallReason = "This installation cannot update itself."
		}
		if asset.URL != "" {
			status.DownloadURL = asset.URL
		}
		return
	}
	if asset.URL == "" {
		status.InstallReason = "No download is available for this platform yet. Open the release page to update manually."
		return
	}
	if !assetCompatible(target.Mode, asset.Name) {
		status.installManual(asset.URL, "The release only provides an installer or package that must be run manually.")
		return
	}
	if status.AssetSHA256 == "" {
		status.installManual(asset.URL, "The release has no SHA-256 checksum for this download, so automatic installation is disabled.")
		return
	}
	if !target.Writable {
		status.installManual(asset.URL, "The application folder is not writable. Move the app to a user-writable folder or update manually.")
		return
	}
	status.CanSelfUpdate = true
	status.DownloadURL = asset.URL
}

// installManual switches the status to a guided/manual install with one reason.
func (s *UpdateStatus) installManual(downloadURL, reason string) {
	s.InstallMode = installModeGuided
	s.InstallReason = reason
	s.DownloadURL = downloadURL
}

// finishUpdateStatus stamps the check time, stores the status, and returns it.
func (a *App) finishUpdateStatus(status UpdateStatus) UpdateStatus {
	status.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	a.storeUpdateStatus(status)
	return status
}

func (a *App) storeUpdateStatus(status UpdateStatus) {
	a.mu.Lock()
	if status.InstallJob == nil {
		status.InstallJob = a.updateStatus.InstallJob
	}
	a.updateStatus = status
	a.mu.Unlock()
}

func (a *App) updateLoop(ctx context.Context) {
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if a.updateChecksEnabled() {
				_ = a.CheckForUpdates(ctx)
			}
			timer.Reset(updateCheckInterval)
		}
	}
}
