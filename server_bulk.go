package main

import (
	"fmt"
	"net/http"
	"strings"
)

type bulkActionResponse struct {
	Updated  int      `json:"updated"`
	Removed  int      `json:"removed"`
	Warnings []string `json:"warnings,omitempty"`
}

type BulkAction string

const (
	bulkActionEnable      BulkAction = "enable"
	bulkActionDisable     BulkAction = "disable"
	bulkActionDelete      BulkAction = "delete"
	bulkActionAssign      BulkAction = "assign"
	bulkActionUnassign    BulkAction = "unassign"
	bulkActionGroupAdd    BulkAction = "group_add"
	bulkActionGroupRemove BulkAction = "group_remove"
	bulkActionGroupSet    BulkAction = "group_set"
)

type bulkActionResponsePayload struct {
	Updated  int            `json:"updated"`
	Removed  int            `json:"removed"`
	Warnings []string       `json:"warnings,omitempty"`
	State    DashboardState `json:"state"`
}

type bulkActionRequest struct {
	ChannelIDs []string   `json:"channel_ids"`
	Action     BulkAction `json:"action"`
	WebhookIDs []string   `json:"webhook_ids"`
	Groups     []string   `json:"groups"`
}

// registerBulkRoutes adds the multi-select channel action endpoint and its
// dry-run planner. The main dashboard handler calls this during route
// registration.
func registerBulkRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("POST /api/channels/bulk-action", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request bulkActionRequest
		if !decodeJSON(w, r, &request) {
			return
		}
		result, err := app.BulkChannelAction(request.Action, request.ChannelIDs, request.WebhookIDs, request.Groups)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, bulkActionResponsePayload{
			Updated:  result.Updated,
			Removed:  result.Removed,
			Warnings: result.Warnings,
			State:    app.StateSnapshot(),
		})
	})
	mux.HandleFunc("POST /api/channels/bulk-plan", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request bulkActionRequest
		if !decodeJSON(w, r, &request) {
			return
		}
		plan, err := PlanBulkAction(app.ConfigSnapshot(), request.Action, request.ChannelIDs, request.WebhookIDs, request.Groups)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, plan)
	})
}

// BulkChannelAction applies one action to many channels and persists once.
// Deletes also drop the in-memory status. A check is triggered only for
// enable and assign, matching the single-channel endpoints. Optional group
// values drive the group_add, group_remove, and group_set actions.
func (a *App) BulkChannelAction(action BulkAction, channelIDs []string, webhookIDs []string, groupsInput ...[]string) (bulkActionResponse, error) {
	var groups []string
	for _, values := range groupsInput {
		groups = append(groups, values...)
	}

	var plan BulkPlan
	err := a.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
		computed, changed, err := applyBulkAction(cfg, statuses, action, channelIDs, webhookIDs, groups)
		if err != nil {
			return false, err
		}
		plan = computed
		return changed, nil
	})
	if err != nil {
		return bulkActionResponse{}, err
	}
	response := bulkActionResponse{
		Updated:  plan.Updated,
		Removed:  plan.Removed,
		Warnings: plan.Warnings,
	}
	if plan.Changed == 0 {
		return response, nil
	}

	a.addActivity(deliveryLevelInfo, bulkActionActivityMessage(plan, groups, len(bulkUniqueIDs(webhookIDs))))
	if plan.Action == bulkActionEnable || plan.Action == bulkActionAssign {
		a.triggerCheckBestEffort()
	}
	return response, nil
}

func bulkActionActivityMessage(plan BulkPlan, groups []string, destinations int) string {
	switch plan.Action {
	case bulkActionGroupAdd, bulkActionGroupRemove, bulkActionGroupSet:
		names := strings.Join(normalizeGroups(groups), ", ")
		label := "groups"
		if names != "" {
			label = names
		}
		switch plan.Action {
		case bulkActionGroupAdd:
			return fmt.Sprintf("Added %s to %d streamer%s.", label, plan.Changed, pluralSuffix(plan.Changed))
		case bulkActionGroupRemove:
			return fmt.Sprintf("Removed %s from %d streamer%s.", label, plan.Changed, pluralSuffix(plan.Changed))
		default:
			return fmt.Sprintf("Set groups (%s) for %d streamer%s.", label, plan.Changed, pluralSuffix(plan.Changed))
		}
	default:
		return bulkActionMessage(plan.Action, plan.Updated, plan.Removed, destinations)
	}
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
