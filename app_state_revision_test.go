package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStateRevisionAndUndoMetadata(t *testing.T) {
	app := newTestApp(t)
	handler := newDashboardHandler(app, func() {})

	readState := func() StatePayload {
		t.Helper()
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/state", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET /api/state status = %d body=%s", recorder.Code, recorder.Body.String())
		}
		var payload StatePayload
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode state payload: %v", err)
		}
		return payload
	}

	initial := readState()
	if initial.Revision != 0 || initial.UndoAvailable || initial.UndoLabel != "" {
		t.Fatalf("initial state payload = %+v", initial)
	}
	if len(initial.Config.Channels) != 0 {
		t.Fatalf("initial channels = %d, want 0", len(initial.Config.Channels))
	}

	webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
	channel := addUndoTestChannel(t, app, webhook.ID)
	afterAdd := readState()
	if afterAdd.Revision != app.currentRevision() || afterAdd.Revision == 0 {
		t.Fatalf("revision after add = %d, current = %d", afterAdd.Revision, app.currentRevision())
	}
	if afterAdd.UndoAvailable {
		t.Fatalf("non-destructive add exposed undo: %+v", afterAdd)
	}

	if err := app.RemoveChannel(channel.ID); err != nil {
		t.Fatalf("RemoveChannel: %v", err)
	}
	afterDelete := readState()
	if !afterDelete.UndoAvailable || !strings.HasPrefix(afterDelete.UndoLabel, "Removed ") {
		t.Fatalf("undo metadata after delete = available=%v label=%q", afterDelete.UndoAvailable, afterDelete.UndoLabel)
	}
	if afterDelete.Revision != afterAdd.Revision+1 {
		t.Fatalf("revision after delete = %d, want %d", afterDelete.Revision, afterAdd.Revision+1)
	}

	staleBody, _ := json.Marshal(map[string]uint64{"revision": afterDelete.Revision - 1})
	staleRequest := httptest.NewRequest(http.MethodPost, "/api/undo", bytes.NewReader(staleBody))
	staleRequest.Header.Set("Content-Type", "application/json")
	staleRecorder := httptest.NewRecorder()
	handler.ServeHTTP(staleRecorder, staleRequest)
	if staleRecorder.Code != http.StatusConflict {
		t.Fatalf("stale undo status = %d body=%s", staleRecorder.Code, staleRecorder.Body.String())
	}
	if len(app.ConfigSnapshot().Channels) != 0 {
		t.Fatal("stale undo changed the config")
	}

	currentBody, _ := json.Marshal(map[string]uint64{"revision": afterDelete.Revision})
	currentRequest := httptest.NewRequest(http.MethodPost, "/api/undo", bytes.NewReader(currentBody))
	currentRequest.Header.Set("Content-Type", "application/json")
	currentRecorder := httptest.NewRecorder()
	handler.ServeHTTP(currentRecorder, currentRequest)
	if currentRecorder.Code != http.StatusOK {
		t.Fatalf("undo status = %d body=%s", currentRecorder.Code, currentRecorder.Body.String())
	}
	var response struct {
		State    StatePayload `json:"state"`
		Restored bool         `json:"restored"`
	}
	if err := json.Unmarshal(currentRecorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode undo response: %v", err)
	}
	if !response.Restored {
		t.Fatal("undo response did not report restored=true")
	}
	if response.State.Revision != afterDelete.Revision+1 {
		t.Fatalf("revision after undo = %d, want %d", response.State.Revision, afterDelete.Revision+1)
	}
	if response.State.UndoAvailable || response.State.UndoLabel != "" {
		t.Fatalf("undo stack should be empty: %+v", response.State)
	}
	if len(response.State.Config.Channels) != 1 || response.State.Config.Channels[0].ID != channel.ID {
		t.Fatalf("state after undo channels = %+v", response.State.Config.Channels)
	}

	emptyRequest := httptest.NewRequest(http.MethodPost, "/api/undo", nil)
	emptyRequest.Header.Set("Content-Type", "application/json")
	emptyRecorder := httptest.NewRecorder()
	handler.ServeHTTP(emptyRecorder, emptyRequest)
	if emptyRecorder.Code != http.StatusConflict {
		t.Fatalf("undo with empty stack status = %d body=%s", emptyRecorder.Code, emptyRecorder.Body.String())
	}

	// StateSnapshot keeps its historical DashboardState return type.
	var snapshot DashboardState = app.StateSnapshot()
	if len(snapshot.Config.Channels) != 1 {
		t.Fatalf("StateSnapshot channels = %d, want 1", len(snapshot.Config.Channels))
	}
}
