package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// RouteLoss describes a destination link that would be dropped and the route
// state that would be lost with it.
type RouteLoss struct {
	ChannelID    string   `json:"channel_id"`
	ChannelLogin string   `json:"channel_login,omitempty"`
	ChannelName  string   `json:"channel_name,omitempty"`
	WebhookID    string   `json:"webhook_id"`
	WebhookLabel string   `json:"webhook_label,omitempty"`
	Features     []string `json:"features,omitempty"`
}

// BulkPlan is the dry-run result for one bulk channel action. Counts describe
// the change that applying the action would make.
type BulkPlan struct {
	Action        BulkAction  `json:"action"`
	ChannelCount  int         `json:"channel_count"`
	Updated       int         `json:"updated"`
	Removed       int         `json:"removed"`
	Changed       int         `json:"changed"`
	Warnings      []string    `json:"warnings,omitempty"`
	RemovedRoutes []RouteLoss `json:"removed_routes,omitempty"`
	Enabled       int         `json:"enabled"`
	Disabled      int         `json:"disabled"`
	Assignments   int         `json:"assignments"`
	GroupChanges  int         `json:"group_changes"`
}

// PlanBulkAction computes the effect of a bulk action without mutating cfg.
// BulkChannelAction runs the same applyBulkAction helper so the preview and
// the mutation can never diverge.
func PlanBulkAction(cfg Config, action BulkAction, channelIDs []string, webhookIDs []string, groups []string) (BulkPlan, error) {
	work := cloneConfig(cfg)
	statuses := make(map[string]ChannelStatus, len(work.Channels))
	plan, _, err := applyBulkAction(&work, statuses, action, channelIDs, webhookIDs, groups)
	return plan, err
}

func applyBulkAction(cfg *Config, statuses map[string]ChannelStatus, action BulkAction, channelIDs []string, webhookIDs []string, groups []string) (BulkPlan, bool, error) {
	action = BulkAction(strings.ToLower(strings.TrimSpace(string(action))))
	plan := BulkPlan{Action: action}
	switch action {
	case bulkActionEnable, bulkActionDisable, bulkActionDelete, bulkActionAssign, bulkActionUnassign,
		bulkActionGroupAdd, bulkActionGroupRemove, bulkActionGroupSet:
	default:
		return plan, false, errors.New("action must be enable, disable, delete, assign, unassign, group_add, group_remove, or group_set")
	}

	ids := bulkUniqueIDs(channelIDs)
	if len(ids) == 0 {
		return plan, false, errors.New("select at least one streamer")
	}
	plan.ChannelCount = len(ids)

	var assignedWebhooks []string
	var selectedGroups []string
	switch action {
	case bulkActionAssign, bulkActionUnassign:
		if len(webhookIDs) == 0 {
			return plan, false, errors.New("choose at least one destination")
		}
		resolved, err := bulkResolveDestinations(cfg, webhookIDs)
		if err != nil {
			return plan, false, err
		}
		assignedWebhooks = resolved
	case bulkActionGroupAdd, bulkActionGroupRemove, bulkActionGroupSet:
		resolved, err := bulkNormalizeGroupSelection(groups)
		if err != nil {
			return plan, false, err
		}
		selectedGroups = resolved
	}

	changed := false
	switch action {
	case bulkActionEnable, bulkActionDisable:
		want := action == bulkActionEnable
		for _, channelID := range ids {
			index := channelIndexIn(cfg, channelID)
			if index < 0 {
				continue
			}
			plan.Updated++
			if want {
				plan.Enabled++
			} else {
				plan.Disabled++
			}
			if cfg.Channels[index].Enabled != want {
				cfg.Channels[index].Enabled = want
				plan.Changed++
				changed = true
			}
		}
	case bulkActionDelete:
		selected := make(map[string]bool, len(ids))
		for _, channelID := range ids {
			selected[channelID] = true
		}
		remaining := make([]Channel, 0, len(cfg.Channels))
		trackedRoutes := 0
		for _, channel := range cfg.Channels {
			if !selected[channel.ID] {
				remaining = append(remaining, channel)
				continue
			}
			if channel.Enabled {
				plan.Enabled++
			} else {
				plan.Disabled++
			}
			for _, destination := range channel.Destinations {
				if destination.LiveMessage != nil || destination.Ended != nil {
					trackedRoutes++
				}
			}
			delete(statuses, channel.ID)
			plan.Removed++
			plan.Changed++
			changed = true
		}
		cfg.Channels = remaining
		if trackedRoutes > 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d route(s) have live or ended message state that would be lost", trackedRoutes))
		}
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
			plan.Updated++
			destinations := append([]Destination(nil), cfg.Channels[index].Destinations...)
			channelChanged := false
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
					plan.Assignments++
					channelChanged = true
				}
			} else {
				filtered := make([]Destination, 0, len(destinations))
				for _, destination := range destinations {
					if selected[destination.WebhookID] {
						plan.Assignments++
						if features := routeLossFeatures(destination); len(features) > 0 {
							plan.RemovedRoutes = append(plan.RemovedRoutes, RouteLoss{
								ChannelID:    cfg.Channels[index].ID,
								ChannelLogin: cfg.Channels[index].Login,
								ChannelName:  cfg.Channels[index].DisplayName,
								WebhookID:    destination.WebhookID,
								WebhookLabel: bulkWebhookLabel(cfg, destination.WebhookID),
								Features:     features,
							})
						}
						channelChanged = true
						continue
					}
					filtered = append(filtered, destination)
				}
				destinations = filtered
			}
			if channelChanged {
				cfg.Channels[index].Destinations = destinations
				plan.Changed++
				changed = true
			}
		}
		if len(plan.RemovedRoutes) > 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d route(s) have custom templates or message state that would be lost", len(plan.RemovedRoutes)))
		}
	case bulkActionGroupAdd, bulkActionGroupRemove, bulkActionGroupSet:
		for _, channelID := range ids {
			index := channelIndexIn(cfg, channelID)
			if index < 0 {
				continue
			}
			plan.Updated++
			current := normalizeGroups(cfg.Channels[index].Groups)
			next, changes, err := applyBulkGroupSelection(action, current, selectedGroups)
			if err != nil {
				return plan, false, err
			}
			if changes == 0 {
				continue
			}
			cfg.Channels[index].Groups = next
			plan.GroupChanges += changes
			plan.Changed++
			changed = true
		}
	}
	return plan, changed, nil
}

func bulkUniqueIDs(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func bulkResolveDestinations(cfg *Config, raw []string) ([]string, error) {
	selected := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, value := range raw {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		if webhookIndexIn(cfg, value) < 0 {
			return nil, fmt.Errorf("destination %q was not found", value)
		}
		selected = append(selected, value)
	}
	if len(selected) == 0 {
		return nil, errors.New("choose at least one destination")
	}
	return selected, nil
}

func bulkNormalizeGroupSelection(raw []string) ([]string, error) {
	valid := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, value := range raw {
		value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
		if value == "" || utf8.RuneCountInString(value) > maxGroupNameRunes {
			continue
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		valid = append(valid, value)
	}
	if len(valid) == 0 {
		return nil, errors.New("choose at least one group")
	}
	if len(valid) > maxChannelGroups {
		return nil, fmt.Errorf("streamers can have at most %d groups", maxChannelGroups)
	}
	return normalizeGroups(valid), nil
}

func applyBulkGroupSelection(action BulkAction, current, selected []string) ([]string, int, error) {
	switch action {
	case bulkActionGroupAdd:
		result := append([]string(nil), current...)
		seen := make(map[string]bool, len(result)+len(selected))
		for _, group := range result {
			seen[strings.ToLower(group)] = true
		}
		added := 0
		for _, group := range selected {
			key := strings.ToLower(group)
			if seen[key] {
				continue
			}
			if len(result) >= maxChannelGroups {
				return nil, 0, fmt.Errorf("streamers can have at most %d groups", maxChannelGroups)
			}
			seen[key] = true
			result = append(result, group)
			added++
		}
		if added == 0 {
			return current, 0, nil
		}
		return normalizeGroups(result), added, nil
	case bulkActionGroupRemove:
		remove := make(map[string]bool, len(selected))
		for _, group := range selected {
			remove[strings.ToLower(group)] = true
		}
		kept := make([]string, 0, len(current))
		removed := 0
		for _, group := range current {
			if remove[strings.ToLower(group)] {
				removed++
				continue
			}
			kept = append(kept, group)
		}
		if removed == 0 {
			return current, 0, nil
		}
		return normalizeGroups(kept), removed, nil
	case bulkActionGroupSet:
		currentKeys := make(map[string]bool, len(current))
		for _, group := range current {
			currentKeys[strings.ToLower(group)] = true
		}
		selectedKeys := make(map[string]bool, len(selected))
		for _, group := range selected {
			selectedKeys[strings.ToLower(group)] = true
		}
		changes := 0
		for key := range selectedKeys {
			if !currentKeys[key] {
				changes++
			}
		}
		for key := range currentKeys {
			if !selectedKeys[key] {
				changes++
			}
		}
		if changes == 0 {
			return current, 0, nil
		}
		return append([]string(nil), selected...), changes, nil
	}
	return current, 0, errors.New("unsupported group action")
}

func routeLossFeatures(destination Destination) []string {
	var features []string
	if destination.Template != nil {
		features = append(features, "custom template")
	}
	if destination.Filters != nil {
		features = append(features, "filters")
	}
	if strings.TrimSpace(destination.ThreadID) != "" {
		features = append(features, "thread ID")
	}
	if strings.TrimSpace(destination.ThreadName) != "" {
		features = append(features, "thread name")
	}
	if strings.TrimSpace(destination.Username) != "" {
		features = append(features, "username")
	}
	if strings.TrimSpace(destination.AvatarURL) != "" {
		features = append(features, "avatar")
	}
	if len(destination.Buttons) > 0 {
		features = append(features, "buttons")
	}
	if destination.Cleanup != nil {
		features = append(features, "cleanup")
	}
	if destination.LiveMessage != nil {
		features = append(features, "live message")
	}
	if destination.Ended != nil {
		features = append(features, "ended message")
	}
	return features
}

func bulkWebhookLabel(cfg *Config, webhookID string) string {
	index := webhookIndexIn(cfg, webhookID)
	if index < 0 {
		return ""
	}
	return cfg.Webhooks[index].Label
}
