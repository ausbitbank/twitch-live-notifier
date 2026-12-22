package main

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync"
)

const maxUndoEntries = 20

var (
	errRevisionConflict = errors.New("the settings changed since this action; refresh and try again")
	errUndoUnavailable  = errors.New("there is nothing to undo")
)

// StatePayload extends the dashboard snapshot with the edit revision and undo
// metadata used by the dashboard to detect stale state and offer undo.
type StatePayload struct {
	DashboardState
	Revision      uint64 `json:"revision"`
	UndoAvailable bool   `json:"undo_available"`
	UndoLabel     string `json:"undo_label,omitempty"`
}

type undoEntry struct {
	Label    string
	Revision uint64
	Config   Config
	Statuses map[string]ChannelStatus
}

type appEditState struct {
	mu            sync.Mutex
	revision      uint64
	undo          []undoEntry
	saved         Config
	savedStatuses map[string]ChannelStatus
	savedReady    bool
}

var appEditStates sync.Map // map[*App]*appEditState

func (a *App) editState() *appEditState {
	if value, ok := appEditStates.Load(a); ok {
		return value.(*appEditState)
	}
	state := &appEditState{}
	actual, _ := appEditStates.LoadOrStore(a, state)
	return actual.(*appEditState)
}

// currentRevision returns the revision of the last successful config save.
func (a *App) currentRevision() uint64 {
	state := a.editState()
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.revision
}

// StatePayload returns the dashboard snapshot plus the edit revision and undo
// availability. StateSnapshot keeps its historical return type.
func (a *App) StatePayload() StatePayload {
	payload := StatePayload{DashboardState: a.StateSnapshot()}
	state := a.editState()
	state.mu.Lock()
	payload.Revision = state.revision
	if len(state.undo) > 0 {
		payload.UndoAvailable = true
		payload.UndoLabel = state.undo[len(state.undo)-1].Label
	}
	state.mu.Unlock()
	return payload
}

func cloneStatuses(statuses map[string]ChannelStatus) map[string]ChannelStatus {
	clone := make(map[string]ChannelStatus, len(statuses))
	for id, status := range statuses {
		clone[id] = status
	}
	return clone
}

// seedEditBaselineLocked records the pre-mutation config and statuses as the
// baseline used to decide whether a mutation is destructive and to build undo
// snapshots. The caller must hold a.mu.
func (a *App) seedEditBaselineLocked() {
	state := a.editState()
	state.mu.Lock()
	defer state.mu.Unlock()
	state.saved = cloneConfig(a.cfg)
	state.savedStatuses = cloneStatuses(a.statuses)
	state.savedReady = true
}

// persistBaselineLocked returns the config and statuses from before the save.
// Most mutations seed the baseline before changing a.cfg. Direct persistLocked
// callers (settings updates, channel additions) may save before any baseline
// exists; in that case the previous config is read from disk.
func (a *App) persistBaselineLocked() (Config, map[string]ChannelStatus) {
	state := a.editState()
	state.mu.Lock()
	if state.savedReady && reflect.DeepEqual(state.saved, a.cfg) {
		// The config is unchanged since the baseline was captured, so live
		// status updates happened without a save. Use the current statuses.
		cfg := cloneConfig(a.cfg)
		statuses := cloneStatuses(a.statuses)
		state.mu.Unlock()
		return cfg, statuses
	}
	if state.savedReady {
		cfg := cloneConfig(state.saved)
		statuses := cloneStatuses(state.savedStatuses)
		state.mu.Unlock()
		return cfg, statuses
	}
	state.mu.Unlock()
	previous, err := loadConfig(a.configPath)
	if err != nil {
		previous = defaultConfig()
	}
	return previous, cloneStatuses(a.statuses)
}

// destructiveChange describes the most significant destructive change between
// two configs. It returns a human label for undo and a bounded machine reason
// for SSE and snapshot filenames. Non-destructive changes return empty values.
func destructiveChange(previous, current Config) (string, string) {
	currentChannels := make(map[string]Channel, len(current.Channels))
	for _, channel := range current.Channels {
		currentChannels[channel.ID] = channel
	}
	var removedChannels []string
	for _, channel := range previous.Channels {
		if _, ok := currentChannels[channel.ID]; !ok {
			removedChannels = append(removedChannels, channelLabel(channel))
		}
	}
	if len(removedChannels) > 0 {
		if len(removedChannels) == 1 {
			return "Removed " + removedChannels[0] + ".", "channel-removed"
		}
		return fmt.Sprintf("Removed %d channels.", len(removedChannels)), "channel-removed"
	}

	currentWebhooks := make(map[string]Webhook, len(current.Webhooks))
	for _, webhook := range current.Webhooks {
		currentWebhooks[webhook.ID] = webhook
	}
	var removedWebhooks []string
	for _, webhook := range previous.Webhooks {
		if _, ok := currentWebhooks[webhook.ID]; !ok {
			label := webhook.Label
			if label == "" {
				label = webhook.ID
			}
			removedWebhooks = append(removedWebhooks, label)
		}
	}
	if len(removedWebhooks) > 0 {
		if len(removedWebhooks) == 1 {
			return "Removed destination " + removedWebhooks[0] + ".", "webhook-removed"
		}
		return fmt.Sprintf("Removed %d destinations.", len(removedWebhooks)), "webhook-removed"
	}

	for _, previousChannel := range previous.Channels {
		currentChannel, ok := currentChannels[previousChannel.ID]
		if !ok {
			continue
		}
		remaining := make(map[string]bool, len(currentChannel.Destinations))
		for _, destination := range currentChannel.Destinations {
			remaining[destination.WebhookID] = true
		}
		for _, destination := range previousChannel.Destinations {
			if !remaining[destination.WebhookID] {
				return "Removed destinations from " + channelLabel(previousChannel) + ".", "destinations-removed"
			}
		}
	}

	for _, previousChannel := range previous.Channels {
		currentChannel, ok := currentChannels[previousChannel.ID]
		if !ok {
			continue
		}
		if !reflect.DeepEqual(previousChannel.Filters, currentChannel.Filters) {
			return "Changed filters for " + channelLabel(previousChannel) + ".", "filters-changed"
		}
	}

	if !reflect.DeepEqual(previous.Settings, current.Settings) {
		return "Changed settings.", "settings-changed"
	}
	return "", ""
}

func channelLabel(channel Channel) string {
	if channel.DisplayName != "" {
		return channel.DisplayName
	}
	if channel.Login != "" {
		return channel.Login
	}
	return channel.ID
}

// recordSaveLocked updates the revision, pushes a bounded undo snapshot when
// the save was destructive, and broadcasts the new revision. The caller must
// hold a.mu.
func (a *App) recordSaveLocked(previous Config, previousStatuses map[string]ChannelStatus, forcedLabel, forcedReason string, forceSnapshot bool) uint64 {
	label, reason := destructiveChange(previous, a.cfg)
	if forcedLabel != "" || forcedReason != "" {
		label = forcedLabel
		reason = forcedReason
	}
	if reason == "" {
		reason = "config"
	}

	state := a.editState()
	state.mu.Lock()
	if label != "" {
		state.undo = append(state.undo, undoEntry{
			Label:    label,
			Revision: state.revision + 1,
			Config:   cloneConfig(previous),
			Statuses: cloneStatuses(previousStatuses),
		})
		if len(state.undo) > maxUndoEntries {
			state.undo = append([]undoEntry(nil), state.undo[len(state.undo)-maxUndoEntries:]...)
		}
	}
	state.revision++
	revision := state.revision
	state.saved = cloneConfig(a.cfg)
	state.savedStatuses = cloneStatuses(a.statuses)
	state.savedReady = true
	state.mu.Unlock()

	if forceSnapshot || label != "" {
		if err := a.writeSnapshotConfig(reason, cloneConfig(a.cfg)); err != nil {
			a.addActivityLocked(deliveryLevelError, "Could not write an automatic backup: "+err.Error())
		}
	}
	broadcastSSE(a, revision, reason)
	return revision
}

// Undo restores the snapshot taken before the most recent destructive change.
// When expectedRevision is non-zero it must match the current revision.
func (a *App) Undo(expectedRevision uint64) error {
	a.mu.Lock()
	state := a.editState()
	state.mu.Lock()
	if expectedRevision != 0 && expectedRevision != state.revision {
		state.mu.Unlock()
		a.mu.Unlock()
		return errRevisionConflict
	}
	if len(state.undo) == 0 {
		state.mu.Unlock()
		a.mu.Unlock()
		return errUndoUnavailable
	}
	entry := state.undo[len(state.undo)-1]
	nextCfg := cloneConfig(entry.Config)
	nextStatuses := cloneStatuses(entry.Statuses)
	state.mu.Unlock()

	previousCfg := a.cfg
	previousStatuses := a.statuses
	a.cfg = nextCfg
	a.statuses = nextStatuses
	if err := saveConfig(a.configPath, a.cfg); err != nil {
		a.cfg = previousCfg
		a.statuses = previousStatuses
		a.addActivityLocked(deliveryLevelError, err.Error())
		a.mu.Unlock()
		return fmt.Errorf("%w: %w", errStateSave, err)
	}

	state.mu.Lock()
	if len(state.undo) > 0 {
		state.undo = state.undo[:len(state.undo)-1]
	}
	state.revision++
	revision := state.revision
	state.saved = cloneConfig(a.cfg)
	state.savedStatuses = cloneStatuses(a.statuses)
	state.savedReady = true
	state.mu.Unlock()

	a.addActivityLocked(deliveryLevelInfo, "Undid: "+entry.Label)
	if err := a.writeSnapshotConfig("undo", cloneConfig(nextCfg)); err != nil {
		a.addActivityLocked(deliveryLevelError, "Could not write an automatic backup: "+err.Error())
	}
	a.mu.Unlock()

	broadcastSSE(a, revision, "undo")
	a.triggerCheckBestEffort()
	return nil
}

func registerUndoRoutes(mux *http.ServeMux, app *App) {
	if mux == nil {
		return
	}
	mux.HandleFunc("POST /api/undo", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Revision uint64 `json:"revision"`
		}
		if !decodeOptionalJSON(w, r, &request) {
			return
		}
		if err := app.Undo(request.Revision); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"state":    app.StatePayload(),
			"restored": true,
		})
	})
}
