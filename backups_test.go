package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBackupAutoSnapshotsEncryptedAndPruned(t *testing.T) {
	app := newTestApp(t)
	injectWebhook(t, app, "Community", undoTestWebhookURL)

	if err := app.snapshotConfig("first"); err != nil {
		t.Fatalf("snapshotConfig: %v", err)
	}
	dir := app.backupDir()
	keyInfo, err := os.Stat(app.backupKeyPath())
	if err != nil {
		t.Fatalf("stat backup key: %v", err)
	}
	if runtime.GOOS != "windows" && keyInfo.Mode().Perm() != 0o600 {
		t.Fatalf("backup key mode = %o, want 600", keyInfo.Mode().Perm())
	}
	snapshots, err := listBackups(dir)
	if err != nil {
		t.Fatalf("listBackups: %v", err)
	}
	if len(snapshots) != 1 || snapshots[0].Reason != "first" || snapshots[0].Size == 0 {
		t.Fatalf("snapshots = %+v", snapshots)
	}
	info, err := os.Stat(filepath.Join(dir, snapshots[0].Name))
	if err != nil {
		t.Fatalf("stat snapshot: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode = %o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(filepath.Join(dir, snapshots[0].Name))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if bytes.Contains(raw, []byte(undoTestWebhookURL)) || bytes.Contains(raw, []byte("Community")) {
		t.Fatal("automatic snapshot leaked config secrets in plaintext")
	}
	var envelope backupEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode snapshot envelope: %v", err)
	}
	if envelope.KDF != backupKDFLocalKey || envelope.Format != backupFormat {
		t.Fatalf("snapshot envelope = %+v", envelope)
	}
	key, err := app.loadOrCreateBackupKey()
	if err != nil {
		t.Fatalf("loadOrCreateBackupKey: %v", err)
	}
	plaintext, err := decryptBackupWithKey(raw, key)
	if err != nil {
		t.Fatalf("decrypt snapshot: %v", err)
	}
	if !bytes.Contains(plaintext, []byte("Community")) {
		t.Fatal("decrypted snapshot is missing the webhook label")
	}

	exported, err := app.ExportConfigJSON(true)
	if err != nil {
		t.Fatalf("ExportConfigJSON: %v", err)
	}
	if strings.Contains(string(exported), backupDirName) || strings.Contains(string(exported), backupKeyFileName) {
		t.Fatal("config export leaked backup storage metadata")
	}

	for i := range maxAutoSnapshots + 2 {
		if err := app.snapshotConfig("change-" + string(rune('a'+i))); err != nil {
			t.Fatalf("snapshotConfig %d: %v", i, err)
		}
	}
	snapshots, err = listBackups(dir)
	if err != nil {
		t.Fatalf("listBackups after pruning: %v", err)
	}
	if len(snapshots) != maxAutoSnapshots {
		t.Fatalf("snapshot count = %d, want %d", len(snapshots), maxAutoSnapshots)
	}
	reasons := make(map[string]bool, len(snapshots))
	for _, snapshot := range snapshots {
		reasons[snapshot.Reason] = true
	}
	if reasons["first"] || reasons["change-a"] || reasons["change-b"] {
		t.Fatalf("pruning kept old snapshots: %+v", snapshots)
	}
	if !reasons["change-c"] || !reasons["change-l"] {
		t.Fatalf("pruning dropped newer snapshots: %+v", snapshots)
	}
}

func TestBackupRestoreAndHTTPRoutes(t *testing.T) {
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
	channel := addUndoTestChannel(t, app, webhook.ID)
	if err := app.snapshotConfig("with-channel"); err != nil {
		t.Fatalf("snapshotConfig: %v", err)
	}
	handler := newDashboardHandler(app, func() {})

	// Create an encrypted export over HTTP.
	exportBody, _ := json.Marshal(map[string]string{"passphrase": "export-passphrase"})
	exportRequest := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewReader(exportBody))
	exportRequest.Header.Set("Content-Type", "application/json")
	exportRecorder := httptest.NewRecorder()
	handler.ServeHTTP(exportRecorder, exportRequest)
	if exportRecorder.Code != http.StatusOK {
		t.Fatalf("backup export status = %d body=%s", exportRecorder.Code, exportRecorder.Body.String())
	}
	if disposition := exportRecorder.Header().Get("Content-Disposition"); !strings.Contains(disposition, "backup-") || !strings.Contains(disposition, ".tldbackup") {
		t.Fatalf("Content-Disposition = %q", disposition)
	}
	if contentType := exportRecorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("Content-Type = %q", contentType)
	}
	envelope := exportRecorder.Body.String()
	if strings.Contains(envelope, undoTestWebhookURL) || strings.Contains(envelope, "Streamer") {
		t.Fatal("encrypted export leaked plaintext config")
	}

	// Change config, then import the encrypted export.
	if err := app.RemoveChannel(channel.ID); err != nil {
		t.Fatalf("RemoveChannel: %v", err)
	}
	if len(app.ConfigSnapshot().Channels) != 0 {
		t.Fatal("channel removal failed")
	}
	importBody, _ := json.Marshal(map[string]string{"passphrase": "export-passphrase", "data": envelope})
	importRequest := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(importBody))
	importRequest.Header.Set("Content-Type", "application/json")
	importRecorder := httptest.NewRecorder()
	handler.ServeHTTP(importRecorder, importRequest)
	if importRecorder.Code != http.StatusOK {
		t.Fatalf("backup import status = %d body=%s", importRecorder.Code, importRecorder.Body.String())
	}
	cfg := app.ConfigSnapshot()
	if len(cfg.Channels) != 1 || len(cfg.Webhooks) != 1 || len(cfg.Channels[0].Destinations) != 1 {
		t.Fatalf("config after encrypted import = %+v", cfg)
	}

	// Wrong passphrase is rejected and leaves config alone.
	if err := app.RemoveChannel(channel.ID); err != nil {
		t.Fatalf("RemoveChannel: %v", err)
	}
	badBody, _ := json.Marshal(map[string]string{"passphrase": "wrong-passphrase", "data": envelope})
	badRequest := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(badBody))
	badRequest.Header.Set("Content-Type", "application/json")
	badRecorder := httptest.NewRecorder()
	handler.ServeHTTP(badRecorder, badRequest)
	if badRecorder.Code != http.StatusBadRequest {
		t.Fatalf("wrong passphrase status = %d, want 400", badRecorder.Code)
	}
	if len(app.ConfigSnapshot().Channels) != 0 {
		t.Fatal("failed import changed config")
	}

	// Restore the earlier automatic snapshot.
	snapshots, err := listBackups(app.backupDir())
	if err != nil {
		t.Fatalf("listBackups: %v", err)
	}
	snapshotName := ""
	for _, snapshot := range snapshots {
		if snapshot.Reason == "with-channel" {
			snapshotName = snapshot.Name
			break
		}
	}
	if snapshotName == "" {
		t.Fatal("the with-channel snapshot was not found")
	}
	restoreRequest := httptest.NewRequest(http.MethodPost, "/api/backups/"+snapshotName+"/restore", nil)
	restoreRequest.Header.Set("Content-Type", "application/json")
	restoreRecorder := httptest.NewRecorder()
	handler.ServeHTTP(restoreRecorder, restoreRequest)
	if restoreRecorder.Code != http.StatusOK {
		t.Fatalf("snapshot restore status = %d body=%s", restoreRecorder.Code, restoreRecorder.Body.String())
	}
	if len(app.ConfigSnapshot().Channels) != 1 {
		t.Fatal("snapshot restore did not restore the channel")
	}

	// List and delete snapshots.
	listRequest := httptest.NewRequest(http.MethodGet, "/api/backups", nil)
	listRecorder := httptest.NewRecorder()
	handler.ServeHTTP(listRecorder, listRequest)
	if listRecorder.Code != http.StatusOK {
		t.Fatalf("list backups status = %d", listRecorder.Code)
	}
	var listResponse struct {
		Backups []backupSnapshot `json:"backups"`
	}
	if err := json.Unmarshal(listRecorder.Body.Bytes(), &listResponse); err != nil {
		t.Fatalf("decode list backups: %v", err)
	}
	if len(listResponse.Backups) == 0 || listResponse.Backups[0].Name == "" {
		t.Fatalf("list backups = %+v", listResponse.Backups)
	}
	firstName := listResponse.Backups[0].Name
	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/backups/"+firstName, nil)
	deleteRequest.Header.Set("Content-Type", "application/json")
	deleteRecorder := httptest.NewRecorder()
	handler.ServeHTTP(deleteRecorder, deleteRequest)
	if deleteRecorder.Code != http.StatusOK {
		t.Fatalf("delete backup status = %d body=%s", deleteRecorder.Code, deleteRecorder.Body.String())
	}
	if _, err := os.Stat(filepath.Join(app.backupDir(), firstName)); !os.IsNotExist(err) {
		t.Fatalf("deleted snapshot still exists: %v", err)
	}

	missingRequest := httptest.NewRequest(http.MethodDelete, "/api/backups/"+firstName, nil)
	missingRequest.Header.Set("Content-Type", "application/json")
	missingRecorder := httptest.NewRecorder()
	handler.ServeHTTP(missingRecorder, missingRequest)
	if missingRecorder.Code != http.StatusNotFound {
		t.Fatalf("missing backup delete status = %d, want 404", missingRecorder.Code)
	}
}

func TestBackupSnapshotPathValidation(t *testing.T) {
	app := newTestApp(t)
	if err := app.restoreSnapshot("../config.json"); err == nil {
		t.Fatal("restoreSnapshot accepted a path traversal")
	}
	if err := app.deleteSnapshot("not-a-snapshot.json"); err == nil {
		t.Fatal("deleteSnapshot accepted an invalid name")
	}
	if err := app.restoreSnapshot("snapshot-20260101T000000.000000000Z-missing.json"); err == nil {
		t.Fatal("restoreSnapshot accepted a missing snapshot")
	}
}
