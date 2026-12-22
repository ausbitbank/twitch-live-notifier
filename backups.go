package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	backupDirName      = "config-backups"
	backupKeyFileName  = "backup.key"
	snapshotPrefix     = "snapshot-"
	snapshotSuffix     = ".json"
	maxAutoSnapshots   = 10
	snapshotTimeLayout = "20060102T150405.000000000Z"
)

var (
	errBackupNotFound = errors.New("the backup snapshot was not found")
	backupKeyMu       sync.Mutex
)

type backupSnapshot struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	Size      int64     `json:"size"`
	Reason    string    `json:"reason"`
}

func (a *App) backupDir() string {
	return filepath.Join(a.DataDir(), backupDirName)
}

func (a *App) backupKeyPath() string {
	return filepath.Join(a.backupDir(), backupKeyFileName)
}

// loadOrCreateBackupKey returns the local 32-byte key used to encrypt automatic
// snapshots. The key file is created with owner-only permissions when missing.
func (a *App) loadOrCreateBackupKey() ([]byte, error) {
	backupKeyMu.Lock()
	defer backupKeyMu.Unlock()
	dir := a.backupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("could not create the backup folder: %w", err)
	}
	keyPath := a.backupKeyPath()
	data, err := os.ReadFile(keyPath)
	if err == nil {
		if len(data) != backupKeySize {
			return nil, errors.New("the local backup key file is damaged")
		}
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("could not read the local backup key: %w", err)
	}
	key := make([]byte, backupKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("could not generate the local backup key: %w", err)
	}
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return nil, fmt.Errorf("could not save the local backup key: %w", err)
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		return nil, fmt.Errorf("could not protect the local backup key: %w", err)
	}
	return key, nil
}

// snapshotConfig stores an encrypted config snapshot and prunes old ones.
func (a *App) snapshotConfig(reason string) error {
	return a.writeSnapshotConfig(reason, a.ConfigSnapshot())
}

func (a *App) writeSnapshotConfig(reason string, cfg Config) error {
	dir := a.backupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("could not create the backup folder: %w", err)
	}
	key, err := a.loadOrCreateBackupKey()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	exported := exportConfigFrom(cfg, true, now)
	data, err := json.MarshalIndent(exported, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode the config snapshot: %w", err)
	}
	data = append(data, '\n')
	envelope, err := encryptBackupWithKey(data, key)
	if err != nil {
		return err
	}
	name := nextSnapshotName(dir, reason, now)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, envelope, 0o600); err != nil {
		return fmt.Errorf("could not write the config snapshot: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("could not protect the config snapshot: %w", err)
	}
	return pruneSnapshots(dir, maxAutoSnapshots)
}

func snapshotReasonSlug(reason string) string {
	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(reason)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			builder.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && builder.Len() > 0 {
			builder.WriteByte('-')
			lastDash = true
		}
		if builder.Len() >= 32 {
			break
		}
	}
	slug := strings.Trim(builder.String(), "-")
	if slug == "" {
		return "config"
	}
	return slug
}

func nextSnapshotName(dir, reason string, now time.Time) string {
	slug := snapshotReasonSlug(reason)
	for i := range 1000 {
		name := snapshotPrefix + now.Add(time.Duration(i)).Format(snapshotTimeLayout) + "-" + slug + snapshotSuffix
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			return name
		}
	}
	return snapshotPrefix + now.Format(snapshotTimeLayout) + "-" + slug + snapshotSuffix
}

func parseSnapshotName(name string) (time.Time, string, bool) {
	if !strings.HasPrefix(name, snapshotPrefix) || !strings.HasSuffix(name, snapshotSuffix) {
		return time.Time{}, "", false
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(name, snapshotPrefix), snapshotSuffix)
	parts := strings.SplitN(trimmed, "-", 2)
	if len(parts) != 2 || parts[1] == "" {
		return time.Time{}, "", false
	}
	created, err := time.Parse(snapshotTimeLayout, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return created.UTC(), parts[1], true
}

func listBackups(dir string) ([]backupSnapshot, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []backupSnapshot{}, nil
		}
		return nil, err
	}
	snapshots := make([]backupSnapshot, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		created, reason, ok := parseSnapshotName(entry.Name())
		if !ok {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		snapshots = append(snapshots, backupSnapshot{
			Name:      entry.Name(),
			CreatedAt: created,
			Size:      info.Size(),
			Reason:    reason,
		})
	}
	sort.Slice(snapshots, func(i, j int) bool {
		if snapshots[i].CreatedAt.Equal(snapshots[j].CreatedAt) {
			return snapshots[i].Name > snapshots[j].Name
		}
		return snapshots[i].CreatedAt.After(snapshots[j].CreatedAt)
	})
	return snapshots, nil
}

func pruneSnapshots(dir string, keep int) error {
	snapshots, err := listBackups(dir)
	if err != nil {
		return err
	}
	if keep < 0 {
		keep = 0
	}
	for _, snapshot := range snapshots[min(keep, len(snapshots)):] {
		if err := os.Remove(filepath.Join(dir, snapshot.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (a *App) snapshotPath(name string) (string, error) {
	if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return "", errBackupNotFound
	}
	if _, _, ok := parseSnapshotName(name); !ok {
		return "", errBackupNotFound
	}
	return filepath.Join(a.backupDir(), name), nil
}

func (a *App) restoreSnapshot(name string) error {
	path, err := a.snapshotPath(name)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errBackupNotFound
		}
		return fmt.Errorf("could not read the backup snapshot: %w", err)
	}
	key, err := a.loadOrCreateBackupKey()
	if err != nil {
		return err
	}
	plaintext, err := decryptBackupWithKey(data, key)
	if err != nil {
		return err
	}
	return a.importConfigLabeled(plaintext, "Restored backup snapshot.", "backup-restored")
}

func (a *App) deleteSnapshot(name string) error {
	path, err := a.snapshotPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errBackupNotFound
		}
		return fmt.Errorf("could not delete the backup snapshot: %w", err)
	}
	return nil
}

func registerBackupRoutes(mux *http.ServeMux, app *App) {
	if mux == nil {
		return
	}
	mux.HandleFunc("POST /api/backup/export", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Passphrase string `json:"passphrase"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		now := time.Now().UTC()
		exported := exportConfigFrom(app.ConfigSnapshot(), true, now)
		plaintext, err := json.MarshalIndent(exported, "", "  ")
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, errors.New("could not encode the config backup"))
			return
		}
		plaintext = append(plaintext, '\n')
		envelope, err := EncryptBackup(plaintext, request.Passphrase)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		filename := "backup-" + now.Format("20060102-150405") + ".tldbackup"
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(envelope)
	})

	mux.HandleFunc("POST /api/backup/import", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBackupEnvelopeBytes+2<<20)
		var request struct {
			Passphrase string `json:"passphrase"`
			Data       string `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeAPIError(w, http.StatusBadRequest, errors.New("the encrypted backup is too large"))
				return
			}
			writeAPIError(w, http.StatusBadRequest, errors.New("invalid JSON request"))
			return
		}
		plaintext, err := DecryptBackup([]byte(request.Data), request.Passphrase)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if err := app.importConfigLabeled(plaintext, "Restored settings from an encrypted backup.", "backup-import"); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"state":    app.StatePayload(),
			"restored": true,
		})
	})

	mux.HandleFunc("GET /api/backups", func(w http.ResponseWriter, r *http.Request) {
		snapshots, err := listBackups(app.backupDir())
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, errors.New("could not list the automatic backups"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"backups": snapshots})
	})

	mux.HandleFunc("POST /api/backups/{name}/restore", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.restoreSnapshot(r.PathValue("name")); err != nil {
			switch {
			case errors.Is(err, errBackupNotFound):
				writeAPIError(w, http.StatusNotFound, err)
			case errors.Is(err, errStateSave):
				writeMutationError(w, err)
			default:
				writeAPIError(w, http.StatusBadRequest, err)
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"state":    app.StatePayload(),
			"restored": true,
		})
	})

	mux.HandleFunc("DELETE /api/backups/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.deleteSnapshot(r.PathValue("name")); err != nil {
			if errors.Is(err, errBackupNotFound) {
				writeAPIError(w, http.StatusNotFound, err)
				return
			}
			writeAPIError(w, http.StatusInternalServerError, errors.New("could not delete the backup snapshot"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}
