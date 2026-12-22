package main

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	maxChannelGroups  = 10
	maxGroupNameRunes = 24
)

// GroupInfo is one channel-group chip with the number of streamers using it.
type GroupInfo struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// registerGroupRoutes wires the group summary and rename/delete endpoints. It
// is called from registerChannelRoutes so the dashboard handler stays the
// single route composition point.
func registerGroupRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("GET /api/groups", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"groups": app.GroupSummary()})
	})
	mux.HandleFunc("POST /api/groups/rename", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			From string `json:"from"`
			To   string `json:"to"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if err := app.RenameGroup(request.From, request.To); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("POST /api/groups/delete", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Name string `json:"name"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if err := app.DeleteGroup(request.Name); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
}

// GroupSummary returns every group sorted by name with the number of channels
// that carry it. Group names are matched case-insensitively across channels.
func (a *App) GroupSummary() []GroupInfo {
	if a == nil {
		return []GroupInfo{}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return groupSummaryForConfig(a.cfg)
}

func groupSummaryForConfig(cfg Config) []GroupInfo {
	counts := make(map[string]int)
	names := make(map[string]string)
	for _, channel := range cfg.Channels {
		seen := make(map[string]bool, len(channel.Groups))
		for _, raw := range channel.Groups {
			name := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			counts[key]++
			if _, ok := names[key]; !ok {
				names[key] = name
			}
		}
	}
	result := make([]GroupInfo, 0, len(counts))
	for key, count := range counts {
		result = append(result, GroupInfo{Name: names[key], Count: count})
	}
	sort.Slice(result, func(i, j int) bool {
		left := strings.ToLower(result[i].Name)
		right := strings.ToLower(result[j].Name)
		if left == right {
			return result[i].Name < result[j].Name
		}
		return left < right
	})
	return result
}

// RenameGroup renames a group across every channel in place. Renaming onto an
// existing group merges the two without duplicating names.
func (a *App) RenameGroup(from, to string) error {
	fromName, err := cleanGroupNameInput(from)
	if err != nil {
		return err
	}
	toName, err := cleanGroupNameInput(to)
	if err != nil {
		return err
	}

	changed := false
	err = a.mutateState(func(cfg *Config, _ map[string]ChannelStatus) (bool, error) {
		matched := false
		for index := range cfg.Channels {
			original := cfg.Channels[index].Groups
			groups := append([]string(nil), original...)
			touched := false
			for groupIndex := range groups {
				if strings.EqualFold(groups[groupIndex], fromName) {
					groups[groupIndex] = toName
					touched = true
					matched = true
				}
			}
			if !touched {
				continue
			}
			normalized := normalizeGroups(groups)
			if !sameGroupList(normalized, original) {
				cfg.Channels[index].Groups = normalized
				changed = true
			}
		}
		if !matched {
			return false, errors.New("that group does not exist")
		}
		return changed, nil
	})
	if err != nil {
		return err
	}
	if changed {
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Renamed group %s to %s.", fromName, toName))
	}
	return nil
}

// DeleteGroup removes a group from every channel. Deleting an unknown group is
// a no-op so stale dashboard clicks do not fail.
func (a *App) DeleteGroup(name string) error {
	groupName, err := cleanGroupNameInput(name)
	if err != nil {
		return err
	}
	changed := false
	err = a.mutateState(func(cfg *Config, _ map[string]ChannelStatus) (bool, error) {
		for index := range cfg.Channels {
			groups := cfg.Channels[index].Groups
			remaining := make([]string, 0, len(groups))
			for _, group := range groups {
				if strings.EqualFold(group, groupName) {
					continue
				}
				remaining = append(remaining, group)
			}
			if len(remaining) == len(groups) {
				continue
			}
			cfg.Channels[index].Groups = normalizeGroups(remaining)
			changed = true
		}
		return changed, nil
	})
	if err != nil {
		return err
	}
	if changed {
		a.addActivity(deliveryLevelInfo, "Deleted group "+groupName+".")
	}
	return nil
}

func cleanGroupNameInput(raw string) (string, error) {
	name := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if name == "" {
		return "", errors.New("enter a group name")
	}
	if utf8.RuneCountInString(name) > maxGroupNameRunes {
		return "", fmt.Errorf("group names must be %d characters or fewer", maxGroupNameRunes)
	}
	normalized := normalizeGroups([]string{name})
	if len(normalized) == 0 {
		return "", errors.New("enter a group name")
	}
	return normalized[0], nil
}

func sameGroupList(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
