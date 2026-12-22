package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func groupTestSetChannels(t *testing.T, app *App, channels []Channel) {
	t.Helper()
	app.mu.Lock()
	app.cfg.Channels = channels
	app.mu.Unlock()
}

func groupTestJSON(t *testing.T, method, url, body string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return response.StatusCode, data
}

func TestSetChannelGroupsNormalizesAndRejectsUnknown(t *testing.T) {
	app := newTestApp(t)
	groupTestSetChannels(t, app, []Channel{{ID: "c1", Login: "alpha", DisplayName: "Alpha", Enabled: true}})

	if err := app.SetChannelGroups("c1", []string{" VIP ", "vip", "", strings.Repeat("x", 25), "Streamers", "streamers"}); err != nil {
		t.Fatalf("SetChannelGroups: %v", err)
	}
	got := app.ConfigSnapshot().Channels[0].Groups
	if len(got) != 2 || got[0] != "VIP" || got[1] != "Streamers" {
		t.Fatalf("groups = %v, want [VIP Streamers]", got)
	}

	if err := app.SetChannelGroups("missing", []string{"VIP"}); !errors.Is(err, errChannelNotFound) {
		t.Fatalf("missing channel error = %v, want errChannelNotFound", err)
	}
}

func TestGroupSummarySortsAndCountsGroups(t *testing.T) {
	app := newTestApp(t)
	groupTestSetChannels(t, app, []Channel{
		{ID: "c1", Groups: []string{"VIP", "Streamers"}},
		{ID: "c2", Groups: []string{"Streamers", "VIP", "Artists"}},
		{ID: "c3", Groups: []string{"vip"}},
	})

	got := app.GroupSummary()
	want := []GroupInfo{
		{Name: "Artists", Count: 1},
		{Name: "Streamers", Count: 2},
		{Name: "VIP", Count: 3},
	}
	if len(got) != len(want) {
		t.Fatalf("GroupSummary = %+v, want %+v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("GroupSummary[%d] = %+v, want %+v", index, got[index], want[index])
		}
	}
}

func TestGroupRenameAndDelete(t *testing.T) {
	app := newTestApp(t)
	groupTestSetChannels(t, app, []Channel{
		{ID: "c1", Groups: []string{"VIP", "Streamers"}},
		{ID: "c2", Groups: []string{"VIP"}},
		{ID: "c3"},
	})

	if err := app.RenameGroup("missing", "Other"); err == nil || err.Error() != "that group does not exist" {
		t.Fatalf("rename missing error = %v", err)
	}
	if err := app.RenameGroup("vip", ""); err == nil || err.Error() != "enter a group name" {
		t.Fatalf("rename empty error = %v", err)
	}
	if err := app.RenameGroup("vip", strings.Repeat("y", 25)); err == nil || !strings.Contains(err.Error(), "24 characters") {
		t.Fatalf("rename long error = %v", err)
	}

	if err := app.RenameGroup("vip", "Friends"); err != nil {
		t.Fatalf("RenameGroup: %v", err)
	}
	channels := app.ConfigSnapshot().Channels
	if got := strings.Join(channels[0].Groups, ","); got != "Friends,Streamers" {
		t.Fatalf("c1 groups = %q", got)
	}
	if got := strings.Join(channels[1].Groups, ","); got != "Friends" {
		t.Fatalf("c2 groups = %q", got)
	}

	if err := app.RenameGroup("Friends", "Streamers"); err != nil {
		t.Fatalf("merge RenameGroup: %v", err)
	}
	channels = app.ConfigSnapshot().Channels
	if got := strings.Join(channels[0].Groups, ","); got != "Streamers" {
		t.Fatalf("merged c1 groups = %q", got)
	}
	if got := strings.Join(channels[1].Groups, ","); got != "Streamers" {
		t.Fatalf("merged c2 groups = %q", got)
	}

	if err := app.DeleteGroup("streamers"); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	channels = app.ConfigSnapshot().Channels
	if len(channels[0].Groups) != 0 || len(channels[1].Groups) != 0 {
		t.Fatalf("groups after delete = %+v, %+v", channels[0].Groups, channels[1].Groups)
	}
	if err := app.DeleteGroup("missing"); err != nil {
		t.Fatalf("deleting unknown group should be a no-op: %v", err)
	}
	if err := app.DeleteGroup(" "); err == nil || err.Error() != "enter a group name" {
		t.Fatalf("delete empty error = %v", err)
	}
}

func TestGroupRoutesHTTP(t *testing.T) {
	app := newTestApp(t)
	groupTestSetChannels(t, app, []Channel{
		{ID: "c1", Login: "alpha", DisplayName: "Alpha", Enabled: false, Groups: []string{"VIP", "Streamers"}},
		{ID: "c2", Login: "beta", DisplayName: "Beta", Enabled: true, Groups: []string{"Streamers"}},
	})
	mux := http.NewServeMux()
	registerChannelRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()

	status, data := groupTestJSON(t, http.MethodGet, server.URL+"/api/groups", "")
	if status != http.StatusOK {
		t.Fatalf("GET groups status = %d, body = %s", status, data)
	}
	var summary struct {
		Groups []GroupInfo `json:"groups"`
	}
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatalf("decode groups: %v", err)
	}
	if len(summary.Groups) != 2 || summary.Groups[0].Name != "Streamers" || summary.Groups[0].Count != 2 || summary.Groups[1].Name != "VIP" {
		t.Fatalf("groups response = %+v", summary.Groups)
	}

	status, data = groupTestJSON(t, http.MethodPut, server.URL+"/api/channels/c1", `{"groups":["Team A","team a"]}`)
	if status != http.StatusOK {
		t.Fatalf("PUT groups status = %d, body = %s", status, data)
	}
	var state DashboardState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if got := strings.Join(state.Config.Channels[0].Groups, ","); got != "Team A" {
		t.Fatalf("c1 groups = %q", got)
	}

	status, data = groupTestJSON(t, http.MethodPut, server.URL+"/api/channels/c1", `{"enabled":true}`)
	if status != http.StatusOK {
		t.Fatalf("PUT enabled status = %d, body = %s", status, data)
	}
	if got := strings.Join(app.ConfigSnapshot().Channels[0].Groups, ","); got != "Team A" {
		t.Fatalf("omitted groups wiped groups: %q", got)
	}

	status, data = groupTestJSON(t, http.MethodPut, server.URL+"/api/channels/c1", `{}`)
	if status != http.StatusBadRequest || !strings.Contains(string(data), "no changes supplied") {
		t.Fatalf("empty PUT = %d %s", status, data)
	}

	status, data = groupTestJSON(t, http.MethodPost, server.URL+"/api/groups/rename", `{"from":"team a","to":"Friends"}`)
	if status != http.StatusOK {
		t.Fatalf("rename status = %d, body = %s", status, data)
	}
	if got := strings.Join(app.ConfigSnapshot().Channels[0].Groups, ","); got != "Friends" {
		t.Fatalf("renamed groups = %q", got)
	}

	status, data = groupTestJSON(t, http.MethodPost, server.URL+"/api/groups/rename", `{"from":"missing","to":"Friends"}`)
	if status != http.StatusBadRequest || !strings.Contains(string(data), "that group does not exist") {
		t.Fatalf("rename missing = %d %s", status, data)
	}

	status, data = groupTestJSON(t, http.MethodPost, server.URL+"/api/groups/delete", `{"name":"friends"}`)
	if status != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", status, data)
	}
	if got := strings.Join(app.ConfigSnapshot().Channels[0].Groups, ","); got != "" {
		t.Fatalf("groups after delete = %q", got)
	}
}

func TestBulkGroupActions(t *testing.T) {
	app := newTestApp(t)
	groupTestSetChannels(t, app, []Channel{
		{ID: "c1", Login: "alpha", DisplayName: "Alpha", Enabled: true, Groups: []string{"Existing"}},
		{ID: "c2", Login: "beta", DisplayName: "Beta", Enabled: true},
	})

	response, err := app.BulkChannelAction(bulkActionGroupAdd, []string{"c1", "c2"}, nil, []string{" VIP ", "vip"})
	if err != nil {
		t.Fatalf("group_add: %v", err)
	}
	if response.Updated != 2 {
		t.Fatalf("group_add updated = %d, want 2", response.Updated)
	}
	channels := app.ConfigSnapshot().Channels
	if got := strings.Join(channels[0].Groups, ","); got != "Existing,VIP" {
		t.Fatalf("c1 groups after add = %q", got)
	}
	if got := strings.Join(channels[1].Groups, ","); got != "VIP" {
		t.Fatalf("c2 groups after add = %q", got)
	}

	if _, err := app.BulkChannelAction(bulkActionGroupRemove, []string{"c1", "c2"}, nil, []string{"vip"}); err != nil {
		t.Fatalf("group_remove: %v", err)
	}
	channels = app.ConfigSnapshot().Channels
	if got := strings.Join(channels[0].Groups, ","); got != "Existing" {
		t.Fatalf("c1 groups after remove = %q", got)
	}
	if len(channels[1].Groups) != 0 {
		t.Fatalf("c2 groups after remove = %v", channels[1].Groups)
	}

	if _, err := app.BulkChannelAction(bulkActionGroupSet, []string{"c1", "c2"}, nil, []string{"A", "B"}); err != nil {
		t.Fatalf("group_set: %v", err)
	}
	channels = app.ConfigSnapshot().Channels
	for index, channel := range channels {
		if got := strings.Join(channel.Groups, ","); got != "A,B" {
			t.Fatalf("channel %d groups after set = %q", index, got)
		}
	}

	if _, err := app.BulkChannelAction(bulkActionGroupAdd, []string{"c1"}, nil); err == nil || err.Error() != "choose at least one group" {
		t.Fatalf("group_add without groups error = %v", err)
	}

	fullGroups := make([]string, maxChannelGroups)
	for index := range fullGroups {
		fullGroups[index] = "G" + string(rune('a'+index))
	}
	groupTestSetChannels(t, app, []Channel{
		{ID: "full", Login: "full", DisplayName: "Full", Enabled: true, Groups: fullGroups},
	})
	if _, err := app.BulkChannelAction(bulkActionGroupAdd, []string{"full"}, nil, []string{"New"}); err == nil || !strings.Contains(err.Error(), "at most 10 groups") {
		t.Fatalf("overflow group_add error = %v", err)
	}
	if got := app.ConfigSnapshot().Channels[0].Groups; len(got) != maxChannelGroups {
		t.Fatalf("groups changed after rejected add: %v", got)
	}
	if _, err := app.BulkChannelAction(bulkActionGroupAdd, []string{"full"}, nil, []string{"Ga"}); err != nil {
		t.Fatalf("adding an already-present group at the cap should be a no-op: %v", err)
	}
}

func TestHistoryNewKindsFilter(t *testing.T) {
	log := newDeliveryLogAtPath(filepath.Join(t.TempDir(), deliveryHistoryFilename))
	kinds := []string{
		deliveryKindReminder,
		deliveryKindMilestone,
		deliveryKindFiltered,
		deliveryKindOpsAlert,
		deliveryKindCatchUp,
		deliveryKindUndo,
		deliveryKindBackup,
		deliveryKindEdit,
	}
	for _, kind := range kinds {
		if err := log.Add(DeliveryRecord{Kind: kind, Level: deliveryLevelInfo}); err != nil {
			t.Fatalf("Add %s: %v", kind, err)
		}
	}
	if err := log.Add(DeliveryRecord{Kind: deliveryKindEdited, Level: deliveryLevelSuccess}); err != nil {
		t.Fatalf("Add edited: %v", err)
	}
	for _, kind := range kinds {
		entries, total := log.List(0, DeliveryFilters{Kind: kind})
		want := 1
		if kind == deliveryKindEdit {
			want = 2
		}
		if total != want || len(entries) != want {
			t.Fatalf("filter %s: total = %d, entries = %d, want %d", kind, total, len(entries), want)
		}
		for _, entry := range entries {
			if !deliveryKindMatches(entry.Kind, strings.ToLower(kind)) {
				t.Fatalf("filter %s returned record kind %q", kind, entry.Kind)
			}
		}
	}
	entries, total := log.List(0, DeliveryFilters{Kind: deliveryKindEdited})
	if total != 2 || len(entries) != 2 {
		t.Fatalf("edited filter total = %d, want 2", total)
	}
}
