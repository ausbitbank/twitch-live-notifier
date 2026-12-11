package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type bulkActionResponse struct {
	Updated int `json:"updated"`
	Removed int `json:"removed"`
}

type BulkAction string

const (
	bulkActionEnable   BulkAction = "enable"
	bulkActionDisable  BulkAction = "disable"
	bulkActionDelete   BulkAction = "delete"
	bulkActionAssign   BulkAction = "assign"
	bulkActionUnassign BulkAction = "unassign"
)

type bulkActionResponsePayload struct {
	Updated int            `json:"updated"`
	Removed int            `json:"removed"`
	State   DashboardState `json:"state"`
}

type bulkActionRequest struct {
	ChannelIDs []string   `json:"channel_ids"`
	Action     BulkAction `json:"action"`
	WebhookIDs []string   `json:"webhook_ids"`
}

// registerBulkRoutes adds the multi-select channel action endpoint. The main
// dashboard handler calls this during route registration.
func registerBulkRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("POST /api/channels/bulk-action", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request bulkActionRequest
		if !decodeJSON(w, r, &request) {
			return
		}
		result, err := app.BulkChannelAction(request.Action, request.ChannelIDs, request.WebhookIDs)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, bulkActionResponsePayload{
			Updated: result.Updated,
			Removed: result.Removed,
			State:   app.StateSnapshot(),
		})
	})
}

// BulkChannelAction applies one action to many channels and persists once.
// Deletes also drop the in-memory status. A check is triggered only for
// enable and assign, matching the single-channel endpoints.
func (a *App) BulkChannelAction(action BulkAction, channelIDs []string, webhookIDs []string) (bulkActionResponse, error) {
	action = BulkAction(strings.ToLower(strings.TrimSpace(string(action))))
	switch action {
	case bulkActionEnable, bulkActionDisable, bulkActionDelete, bulkActionAssign, bulkActionUnassign:
	default:
		return bulkActionResponse{}, errors.New("action must be enable, disable, delete, assign, or unassign")
	}

	ids := make([]string, 0, len(channelIDs))
	seenIDs := make(map[string]bool, len(channelIDs))
	for _, channelID := range channelIDs {
		channelID = strings.TrimSpace(channelID)
		if channelID == "" || seenIDs[channelID] {
			continue
		}
		seenIDs[channelID] = true
		ids = append(ids, channelID)
	}
	if len(ids) == 0 {
		return bulkActionResponse{}, errors.New("select at least one streamer")
	}

	var assignedWebhooks []string
	if action == bulkActionAssign || action == bulkActionUnassign {
		if len(webhookIDs) == 0 {
			return bulkActionResponse{}, errors.New("choose at least one destination")
		}
		selected, _, err := a.importDestinations(webhookIDs)
		if err != nil {
			return bulkActionResponse{}, err
		}
		if len(selected) == 0 {
			return bulkActionResponse{}, errors.New("choose at least one destination")
		}
		assignedWebhooks = selected
	}

	response := bulkActionResponse{}
	changed := false
	err := a.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
		switch action {
		case bulkActionEnable, bulkActionDisable:
			want := action == bulkActionEnable
			for _, channelID := range ids {
				index := channelIndexIn(cfg, channelID)
				if index < 0 {
					continue
				}
				response.Updated++
				if cfg.Channels[index].Enabled != want {
					cfg.Channels[index].Enabled = want
					changed = true
				}
			}
		case bulkActionDelete:
			selected := make(map[string]bool, len(ids))
			for _, channelID := range ids {
				selected[channelID] = true
			}
			remaining := make([]Channel, 0, len(cfg.Channels))
			for _, channel := range cfg.Channels {
				if selected[channel.ID] {
					delete(statuses, channel.ID)
					response.Removed++
					changed = true
					continue
				}
				remaining = append(remaining, channel)
			}
			cfg.Channels = remaining
		case bulkActionAssign, bulkActionUnassign:
			selected := make(map[string]bool, len(assignedWebhooks))
			for _, webhookID := range assignedWebhooks {
				selected[webhookID] = true
			}
			for _, channelID := range ids {
				index := channelIndexIn(cfg, channelID)
				if index < 0 {
					continue
				}
				response.Updated++
				destinations := append([]Destination(nil), cfg.Channels[index].Destinations...)
				if action == bulkActionAssign {
					existing := make(map[string]bool, len(destinations))
					for _, destination := range destinations {
						existing[destination.WebhookID] = true
					}
					for _, webhookID := range assignedWebhooks {
						if existing[webhookID] {
							continue
						}
						existing[webhookID] = true
						destinations = append(destinations, Destination{WebhookID: webhookID})
						changed = true
					}
				} else {
					filtered := make([]Destination, 0, len(destinations))
					for _, destination := range destinations {
						if selected[destination.WebhookID] {
							changed = true
							continue
						}
						filtered = append(filtered, destination)
					}
					destinations = filtered
				}
				cfg.Channels[index].Destinations = destinations
			}
		}
		return changed, nil
	})
	if err != nil {
		return bulkActionResponse{}, err
	}
	if !changed {
		return response, nil
	}

	a.addActivity(deliveryLevelInfo, bulkActionMessage(action, response.Updated, response.Removed, len(assignedWebhooks)))
	if action == bulkActionEnable || action == bulkActionAssign {
		a.triggerCheckBestEffort()
	}
	return response, nil
}

func bulkActionMessage(action BulkAction, updated, removed, destinations int) string {
	switch action {
	case bulkActionEnable:
		return fmt.Sprintf("Enabled %d streamer%s.", updated, pluralSuffix(updated))
	case bulkActionDisable:
		return fmt.Sprintf("Disabled %d streamer%s.", updated, pluralSuffix(updated))
	case bulkActionDelete:
		return fmt.Sprintf("Removed %d streamer%s.", removed, pluralSuffix(removed))
	case bulkActionAssign:
		return fmt.Sprintf("Assigned %d streamer%s to %d destination%s.", updated, pluralSuffix(updated), destinations, pluralSuffix(destinations))
	case bulkActionUnassign:
		return fmt.Sprintf("Unassigned %d streamer%s from %d destination%s.", updated, pluralSuffix(updated), destinations, pluralSuffix(destinations))
	}
	return "Updated streamers."
}
