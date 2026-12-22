package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const undoTestWebhookURL = "https://discord.com/api/webhooks/123456789012345678/abcdefghij"

func addUndoTestChannel(t *testing.T, app *App, webhookID string) Channel {
	t.Helper()
	channel := Channel{
		ID:          "chan-1",
		Login:       "streamer",
		DisplayName: "Streamer",
		Enabled:     true,
		Destinations: []Destination{{
			WebhookID: webhookID,
		}},
	}
	if err := app.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
		cfg.Channels = append(cfg.Channels, channel)
		return true, nil
	}); err != nil {
		t.Fatalf("add channel: %v", err)
	}
	return channel
}

func TestUndoDeleteAndRestoreStatuses(t *testing.T) {
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
	channel := addUndoTestChannel(t, app, webhook.ID)

	app.mu.Lock()
	app.statuses[channel.ID] = ChannelStatus{Live: true, Title: "Live title", Viewers: 42}
	app.mu.Unlock()

	beforeRev := app.currentRevision()
	if payload := app.StatePayload(); payload.UndoAvailable {
		t.Fatalf("undo should not be available before a destructive change")
	}
	if err := app.RemoveChannel(channel.ID); err != nil {
		t.Fatalf("RemoveChannel: %v", err)
	}
	afterRemove := app.StatePayload()
	if afterRemove.Revision != beforeRev+1 {
		t.Fatalf("revision after remove = %d, want %d", afterRemove.Revision, beforeRev+1)
	}
	if !afterRemove.UndoAvailable || !strings.Contains(afterRemove.UndoLabel, "Streamer") {
		t.Fatalf("undo metadata = available:%v label:%q", afterRemove.UndoAvailable, afterRemove.UndoLabel)
	}

	handler := newDashboardHandler(app, func() {})
	postUndo := func(revision uint64) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]uint64{"revision": revision})
		request := httptest.NewRequest(http.MethodPost, "/api/undo", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	stale := postUndo(beforeRev)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale undo status = %d, want 409 (body %s)", stale.Code, stale.Body.String())
	}
	if cfg := app.ConfigSnapshot(); len(cfg.Channels) != 0 {
		t.Fatalf("stale undo changed config: %+v", cfg.Channels)
	}

	restored := postUndo(afterRemove.Revision)
	if restored.Code != http.StatusOK {
		t.Fatalf("undo status = %d, want 200 (body %s)", restored.Code, restored.Body.String())
	}
	var response struct {
		Restored bool         `json:"restored"`
		State    StatePayload `json:"state"`
	}
	if err := json.Unmarshal(restored.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode undo response: %v", err)
	}
	if !response.Restored {
		t.Fatalf("restored = false")
	}
	if response.State.Revision != afterRemove.Revision+1 {
		t.Fatalf("revision after undo = %d, want %d", response.State.Revision, afterRemove.Revision+1)
	}
	if response.State.UndoAvailable {
		t.Fatalf("undo still available after restoring the only snapshot")
	}
	cfg := app.ConfigSnapshot()
	if len(cfg.Channels) != 1 || cfg.Channels[0].ID != channel.ID || len(cfg.Channels[0].Destinations) != 1 {
		t.Fatalf("restored channels = %+v", cfg.Channels)
	}
	if status := app.statusFor(channel.ID); !status.Live || status.Title != "Live title" || status.Viewers != 42 {
		t.Fatalf("restored status = %+v", status)
	}
	persisted, err := loadConfig(app.configPath)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if len(persisted.Channels) != 1 || persisted.Channels[0].ID != channel.ID {
		t.Fatalf("persisted channels = %+v", persisted.Channels)
	}

	again := postUndo(response.State.Revision)
	if again.Code != http.StatusConflict {
		t.Fatalf("empty undo status = %d, want 409", again.Code)
	}
}

func TestUndoDestructiveMutationLabels(t *testing.T) {
	t.Run("webhook delete", func(t *testing.T) {
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
		addUndoTestChannel(t, app, webhook.ID)
		if err := app.RemoveWebhook(webhook.ID); err != nil {
			t.Fatalf("RemoveWebhook: %v", err)
		}
		if payload := app.StatePayload(); !strings.Contains(payload.UndoLabel, "Community") {
			t.Fatalf("undo label = %q", payload.UndoLabel)
		}
		if err := app.Undo(0); err != nil {
			t.Fatalf("Undo: %v", err)
		}
		cfg := app.ConfigSnapshot()
		if len(cfg.Webhooks) != 1 || len(cfg.Channels) != 1 || len(cfg.Channels[0].Destinations) != 1 {
			t.Fatalf("restored config = %+v", cfg)
		}
	})

	t.Run("destination removal", func(t *testing.T) {
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
		channel := addUndoTestChannel(t, app, webhook.ID)
		if err := app.SetDestinations(channel.ID, nil); err != nil {
			t.Fatalf("SetDestinations: %v", err)
		}
		if label := app.StatePayload().UndoLabel; !strings.Contains(label, "Streamer") {
			t.Fatalf("undo label = %q", label)
		}
		if err := app.Undo(0); err != nil {
			t.Fatalf("Undo: %v", err)
		}
		if destinations := app.ConfigSnapshot().Channels[0].Destinations; len(destinations) != 1 {
			t.Fatalf("restored destinations = %+v", destinations)
		}
	})

	t.Run("filters change", func(t *testing.T) {
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
		channel := addUndoTestChannel(t, app, webhook.ID)
		if err := app.SetChannelFilters(channel.ID, StreamFilters{MinViewers: 25}); err != nil {
			t.Fatalf("SetChannelFilters: %v", err)
		}
		if label := app.StatePayload().UndoLabel; !strings.Contains(label, "Streamer") {
			t.Fatalf("undo label = %q", label)
		}
		if err := app.Undo(0); err != nil {
			t.Fatalf("Undo: %v", err)
		}
		if filters := app.ConfigSnapshot().Channels[0].Filters; filters.MinViewers != 0 {
			t.Fatalf("restored filters = %+v", filters)
		}
	})

	t.Run("settings change", func(t *testing.T) {
		app := newTestApp(t)
		settings := app.ConfigSnapshot().Settings
		settings.PollSeconds = 300
		if err := app.UpdateSettings(settings); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}
		if label := app.StatePayload().UndoLabel; label != "Changed settings." {
			t.Fatalf("undo label = %q", label)
		}
		if err := app.Undo(0); err != nil {
			t.Fatalf("Undo: %v", err)
		}
		if poll := app.ConfigSnapshot().Settings.PollSeconds; poll != defaultSettings().PollSeconds {
			t.Fatalf("restored poll seconds = %d", poll)
		}
	})

	t.Run("import replace", func(t *testing.T) {
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
		channel := addUndoTestChannel(t, app, webhook.ID)
		exported, err := app.ExportConfigJSON(true)
		if err != nil {
			t.Fatalf("ExportConfigJSON: %v", err)
		}
		if err := app.RemoveChannel(channel.ID); err != nil {
			t.Fatalf("RemoveChannel: %v", err)
		}
		if err := app.ImportConfig(exported); err != nil {
			t.Fatalf("ImportConfig: %v", err)
		}
		if label := app.StatePayload().UndoLabel; !strings.Contains(label, "Restored settings") {
			t.Fatalf("undo label = %q", label)
		}
		if err := app.Undo(0); err != nil {
			t.Fatalf("Undo: %v", err)
		}
		if cfg := app.ConfigSnapshot(); len(cfg.Channels) != 0 || len(cfg.Webhooks) != 1 {
			t.Fatalf("config after undo = %+v", cfg)
		}
	})
}

func TestUndoBoundaryCap(t *testing.T) {
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Community", undoTestWebhookURL)
	const cycles = maxUndoEntries + 5
	for i := range cycles {
		channel := Channel{
			ID:          newID(),
			Login:       "streamer",
			DisplayName: "Streamer " + string(rune('A'+i)),
			Enabled:     true,
			Destinations: []Destination{{
				WebhookID: webhook.ID,
			}},
		}
		if err := app.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
			cfg.Channels = append(cfg.Channels, channel)
			return true, nil
		}); err != nil {
			t.Fatalf("add channel %d: %v", i, err)
		}
		if err := app.RemoveChannel(channel.ID); err != nil {
			t.Fatalf("remove channel %d: %v", i, err)
		}
	}
	state := app.editState()
	state.mu.Lock()
	undoLen := len(state.undo)
	state.mu.Unlock()
	if undoLen != maxUndoEntries {
		t.Fatalf("undo stack length = %d, want %d", undoLen, maxUndoEntries)
	}
	if label := app.StatePayload().UndoLabel; !strings.HasSuffix(label, "Streamer "+string(rune('A'+cycles-1))+".") {
		t.Fatalf("newest undo label = %q", label)
	}
	for range maxUndoEntries {
		if err := app.Undo(0); err != nil {
			t.Fatalf("Undo: %v", err)
		}
	}
	if err := app.Undo(0); err == nil {
		t.Fatal("Undo succeeded past the bounded stack")
	}
	if label := app.StatePayload().UndoLabel; label != "" {
		t.Fatalf("undo label after draining = %q", label)
	}
}
