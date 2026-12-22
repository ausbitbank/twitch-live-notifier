package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func bulkPlanFeatureSet(features []string) map[string]bool {
	set := make(map[string]bool, len(features))
	for _, feature := range features {
		set[feature] = true
	}
	return set
}

func TestBulkPlanUnassignRouteLossWarning(t *testing.T) {
	cfg := Config{
		Webhooks: []Webhook{
			{ID: "w1", Label: "Main"},
			{ID: "w2", Label: "Side"},
		},
		Channels: []Channel{{
			ID:          "c1",
			Login:       "alpha",
			DisplayName: "Alpha",
			Enabled:     true,
			Destinations: []Destination{
				{
					WebhookID:   "w1",
					Template:    &Template{Content: "hello"},
					LiveMessage: &LiveMessage{MessageID: "m1"},
					Cleanup:     &CleanupSettings{Mode: cleanupDelete},
				},
				{WebhookID: "w2"},
			},
		}},
	}

	plan, err := PlanBulkAction(cfg, bulkActionUnassign, []string{"c1"}, []string{"w1"}, nil)
	if err != nil {
		t.Fatalf("PlanBulkAction: %v", err)
	}
	if plan.Action != bulkActionUnassign || plan.ChannelCount != 1 || plan.Updated != 1 || plan.Changed != 1 || plan.Assignments != 1 {
		t.Fatalf("plan counts = %+v", plan)
	}
	if len(plan.RemovedRoutes) != 1 {
		t.Fatalf("removed routes = %+v", plan.RemovedRoutes)
	}
	loss := plan.RemovedRoutes[0]
	if loss.ChannelID != "c1" || loss.WebhookID != "w1" || loss.WebhookLabel != "Main" {
		t.Fatalf("route loss = %+v", loss)
	}
	features := bulkPlanFeatureSet(loss.Features)
	for _, want := range []string{"custom template", "live message", "cleanup"} {
		if !features[want] {
			t.Fatalf("route loss features = %v, missing %q", loss.Features, want)
		}
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0] != "1 route(s) have custom templates or message state that would be lost" {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
	if len(cfg.Channels[0].Destinations) != 2 {
		t.Fatal("PlanBulkAction mutated the input config")
	}

	plain, err := PlanBulkAction(cfg, bulkActionUnassign, []string{"c1"}, []string{"w2"}, nil)
	if err != nil {
		t.Fatalf("plain PlanBulkAction: %v", err)
	}
	if len(plain.Warnings) != 0 || len(plain.RemovedRoutes) != 0 || plain.Assignments != 1 || plain.Changed != 1 {
		t.Fatalf("plain plan = %+v", plain)
	}
}

func TestBulkPlanRouteLossFeatures(t *testing.T) {
	cfg := Config{
		Webhooks: []Webhook{{ID: "w1", Label: "Main"}},
		Channels: []Channel{{
			ID: "c1",
			Destinations: []Destination{{
				WebhookID:   "w1",
				Template:    &Template{Content: "hello"},
				Filters:     &StreamFilters{MinViewers: 5},
				ThreadID:    "123456789012345678",
				ThreadName:  "Live",
				Username:    "Notifier",
				AvatarURL:   "https://example.com/avatar.png",
				Buttons:     []TemplateButton{{Label: "Watch", URL: "https://example.com"}},
				Cleanup:     &CleanupSettings{Mode: cleanupPost},
				LiveMessage: &LiveMessage{MessageID: "m1"},
				Ended:       &EndedRecord{MessageID: "m2"},
			}},
		}},
	}
	plan, err := PlanBulkAction(cfg, bulkActionUnassign, []string{"c1"}, []string{"w1"}, nil)
	if err != nil {
		t.Fatalf("PlanBulkAction: %v", err)
	}
	if len(plan.RemovedRoutes) != 1 {
		t.Fatalf("removed routes = %+v", plan.RemovedRoutes)
	}
	features := bulkPlanFeatureSet(plan.RemovedRoutes[0].Features)
	for _, want := range []string{
		"custom template", "filters", "thread ID", "thread name", "username",
		"avatar", "buttons", "cleanup", "live message", "ended message",
	} {
		if !features[want] {
			t.Fatalf("features = %v, missing %q", plan.RemovedRoutes[0].Features, want)
		}
	}
}

func TestBulkPlanDeleteWarnsTrackedMessages(t *testing.T) {
	cfg := Config{
		Channels: []Channel{
			{ID: "c1", Enabled: true, Destinations: []Destination{{WebhookID: "w1", LiveMessage: &LiveMessage{MessageID: "m1"}}}},
			{ID: "c2", Enabled: false, Destinations: []Destination{{WebhookID: "w1", Ended: &EndedRecord{MessageID: "m2"}}}},
			{ID: "c3", Enabled: true, Destinations: []Destination{{WebhookID: "w1"}}},
		},
	}
	plan, err := PlanBulkAction(cfg, bulkActionDelete, []string{"c1", "c2", "c3"}, nil, nil)
	if err != nil {
		t.Fatalf("PlanBulkAction: %v", err)
	}
	if plan.ChannelCount != 3 || plan.Removed != 3 || plan.Changed != 3 || plan.Enabled != 2 || plan.Disabled != 1 {
		t.Fatalf("delete plan = %+v", plan)
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0] != "2 route(s) have live or ended message state that would be lost" {
		t.Fatalf("delete warnings = %v", plan.Warnings)
	}
	if len(cfg.Channels) != 3 {
		t.Fatal("PlanBulkAction mutated the input config")
	}

	clean, err := PlanBulkAction(cfg, bulkActionDelete, []string{"c3"}, nil, nil)
	if err != nil {
		t.Fatalf("clean PlanBulkAction: %v", err)
	}
	if len(clean.Warnings) != 0 || clean.Removed != 1 || clean.Changed != 1 {
		t.Fatalf("clean delete plan = %+v", clean)
	}
}

func TestBulkPlanCountsEnableDisableAssign(t *testing.T) {
	cfg := Config{
		Webhooks: []Webhook{{ID: "w1", Label: "Main"}},
		Channels: []Channel{
			{ID: "c1", Enabled: false},
			{ID: "c2", Enabled: true, Destinations: []Destination{{WebhookID: "w1"}}},
		},
	}

	enable, err := PlanBulkAction(cfg, " ENABLE ", []string{"c1", "c2", "missing", "c1"}, nil, nil)
	if err != nil {
		t.Fatalf("enable plan: %v", err)
	}
	if enable.Action != bulkActionEnable || enable.ChannelCount != 3 || enable.Updated != 2 || enable.Changed != 1 || enable.Enabled != 2 || enable.Disabled != 0 {
		t.Fatalf("enable plan = %+v", enable)
	}

	disable, err := PlanBulkAction(cfg, bulkActionDisable, []string{"c1", "c2"}, nil, nil)
	if err != nil {
		t.Fatalf("disable plan: %v", err)
	}
	if disable.Updated != 2 || disable.Changed != 1 || disable.Disabled != 2 || disable.Enabled != 0 {
		t.Fatalf("disable plan = %+v", disable)
	}

	assign, err := PlanBulkAction(cfg, bulkActionAssign, []string{"c1", "c2"}, []string{"w1"}, nil)
	if err != nil {
		t.Fatalf("assign plan: %v", err)
	}
	if assign.Updated != 2 || assign.Changed != 1 || assign.Assignments != 1 {
		t.Fatalf("assign plan = %+v", assign)
	}
}

func TestBulkPlanValidation(t *testing.T) {
	cfg := Config{
		Webhooks: []Webhook{{ID: "w1", Label: "Main"}},
		Channels: []Channel{{ID: "c1", Groups: []string{"A"}}},
	}
	tooMany := make([]string, 0, maxChannelGroups+1)
	for index := 0; index <= maxChannelGroups; index++ {
		tooMany = append(tooMany, "Group "+string(rune('A'+index)))
	}
	tests := []struct {
		name     string
		action   BulkAction
		ids      []string
		webhooks []string
		groups   []string
		want     string
	}{
		{name: "bad action", action: "explode", ids: []string{"c1"}, want: "action must be"},
		{name: "no channels", action: bulkActionEnable, want: "select at least one streamer"},
		{name: "assign no destinations", action: bulkActionAssign, ids: []string{"c1"}, want: "choose at least one destination"},
		{name: "assign unknown destination", action: bulkActionAssign, ids: []string{"c1"}, webhooks: []string{"missing"}, want: `destination "missing" was not found`},
		{name: "group no groups", action: bulkActionGroupAdd, ids: []string{"c1"}, want: "choose at least one group"},
		{name: "group too many", action: bulkActionGroupAdd, ids: []string{"c1"}, groups: tooMany, want: "at most 10 groups"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := PlanBulkAction(cfg, test.action, test.ids, test.webhooks, test.groups)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestBulkPlanGroupActions(t *testing.T) {
	cfg := Config{
		Channels: []Channel{
			{ID: "c1", Groups: []string{"Existing"}},
			{ID: "c2"},
		},
	}
	add, err := PlanBulkAction(cfg, bulkActionGroupAdd, []string{"c1", "c2"}, nil, []string{"VIP"})
	if err != nil {
		t.Fatalf("group_add plan: %v", err)
	}
	if add.ChannelCount != 2 || add.Updated != 2 || add.Changed != 2 || add.GroupChanges != 2 {
		t.Fatalf("group_add plan = %+v", add)
	}
	if len(cfg.Channels[0].Groups) != 1 || cfg.Channels[0].Groups[0] != "Existing" {
		t.Fatalf("PlanBulkAction mutated input groups: %v", cfg.Channels[0].Groups)
	}

	remove, err := PlanBulkAction(cfg, bulkActionGroupRemove, []string{"c1", "c2"}, nil, []string{"existing"})
	if err != nil {
		t.Fatalf("group_remove plan: %v", err)
	}
	if remove.Updated != 2 || remove.Changed != 1 || remove.GroupChanges != 1 {
		t.Fatalf("group_remove plan = %+v", remove)
	}

	set, err := PlanBulkAction(cfg, bulkActionGroupSet, []string{"c1", "c2"}, nil, []string{"A", "B"})
	if err != nil {
		t.Fatalf("group_set plan: %v", err)
	}
	if set.Updated != 2 || set.Changed != 2 {
		t.Fatalf("group_set plan = %+v", set)
	}

	// c1 has one group; set to the same group set with different case is a no-op.
	same, err := PlanBulkAction(cfg, bulkActionGroupSet, []string{"c1"}, nil, []string{"existing"})
	if err != nil {
		t.Fatalf("group_set same plan: %v", err)
	}
	if same.Changed != 0 || same.GroupChanges != 0 {
		t.Fatalf("group_set same plan = %+v", same)
	}

	fullGroups := make([]string, maxChannelGroups)
	for index := range fullGroups {
		fullGroups[index] = "G" + string(rune('a'+index))
	}
	fullCfg := Config{Channels: []Channel{
		{ID: "full", Groups: fullGroups},
		{ID: "one", Groups: []string{"Gx"}},
	}}
	if _, err := PlanBulkAction(fullCfg, bulkActionGroupAdd, []string{"full"}, nil, []string{"New"}); err == nil || !strings.Contains(err.Error(), "at most 10 groups") {
		t.Fatalf("overflow group_add error = %v", err)
	}
	noop, err := PlanBulkAction(fullCfg, bulkActionGroupAdd, []string{"full"}, nil, []string{"Ga"})
	if err != nil {
		t.Fatalf("existing group at cap error = %v", err)
	}
	if noop.Changed != 0 || noop.GroupChanges != 0 {
		t.Fatalf("existing group at cap plan = %+v", noop)
	}
}

func TestBulkPlanAndActionHTTP(t *testing.T) {
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Main", "https://discord.com/api/webhooks/1234567890/abcdefghij")
	groupTestSetChannels(t, app, []Channel{{
		ID:          "c1",
		Login:       "alpha",
		DisplayName: "Alpha",
		Enabled:     true,
		Destinations: []Destination{{
			WebhookID: webhook.ID,
			Template:  &Template{Content: "custom"},
		}},
	}})

	mux := http.NewServeMux()
	registerBulkRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()

	body := `{"channel_ids":["c1"],"action":"unassign","webhook_ids":["` + webhook.ID + `"]}`
	status, data := groupTestJSON(t, http.MethodPost, server.URL+"/api/channels/bulk-plan", body)
	if status != http.StatusOK {
		t.Fatalf("bulk-plan status = %d, body = %s", status, data)
	}
	var plan BulkPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if plan.Changed != 1 || plan.Assignments != 1 || len(plan.Warnings) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	if len(app.ConfigSnapshot().Channels[0].Destinations) != 1 {
		t.Fatal("bulk-plan mutated the config")
	}

	status, data = groupTestJSON(t, http.MethodPost, server.URL+"/api/channels/bulk-action", body)
	if status != http.StatusOK {
		t.Fatalf("bulk-action status = %d, body = %s", status, data)
	}
	var result struct {
		Updated  int            `json:"updated"`
		Removed  int            `json:"removed"`
		Warnings []string       `json:"warnings"`
		State    DashboardState `json:"state"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.Updated != 1 || result.Removed != 0 || len(result.Warnings) != 1 {
		t.Fatalf("bulk-action result = %+v", result)
	}
	if len(result.State.Config.Channels[0].Destinations) != 0 {
		t.Fatalf("destinations after unassign = %+v", result.State.Config.Channels[0].Destinations)
	}

	groupBody := `{"channel_ids":["c1"],"action":"group_add","groups":["VIP"]}`
	status, data = groupTestJSON(t, http.MethodPost, server.URL+"/api/channels/bulk-action", groupBody)
	if status != http.StatusOK {
		t.Fatalf("bulk group-action status = %d, body = %s", status, data)
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode group result: %v", err)
	}
	if got := strings.Join(app.ConfigSnapshot().Channels[0].Groups, ","); got != "VIP" {
		t.Fatalf("groups after bulk add = %q", got)
	}

	status, data = groupTestJSON(t, http.MethodPost, server.URL+"/api/channels/bulk-plan", `{"channel_ids":["c1"],"action":"group_add","groups":[]}`)
	if status != http.StatusBadRequest || !strings.Contains(string(data), "choose at least one group") {
		t.Fatalf("invalid plan = %d %s", status, data)
	}
}
