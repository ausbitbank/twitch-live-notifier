package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func newRouteOverridesTestApp(t *testing.T) (*App, Webhook) {
	t.Helper()
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Community", "https://discord.com/api/webhooks/1234567890/abcdefghijklmnopqrstuvwxyz")
	if err := app.mutateConfig(func(cfg *Config) error {
		cfg.Channels = []Channel{{
			ID:          "channel1",
			Login:       "teststreamer",
			DisplayName: "TestStreamer",
			Enabled:     true,
			Destinations: []Destination{{
				WebhookID: webhook.ID,
			}},
		}}
		return nil
	}); err != nil {
		t.Fatalf("setup channel: %v", err)
	}
	return app, webhook
}

func newRouteOverridesTestServer(t *testing.T, app *App) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	registerChannelRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	t.Cleanup(server.Close)
	return server
}

func putRouteOverrides(t *testing.T, server *httptest.Server, channelID, webhookID, body string) (int, DashboardState, string) {
	t.Helper()
	endpoint := server.URL + "/api/channels/" + url.PathEscape(channelID) + "/destinations/" + url.PathEscape(webhookID)
	request, err := http.NewRequest(http.MethodPut, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("send request: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var payload struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(response.Body).Decode(&payload)
		return response.StatusCode, DashboardState{}, payload.Error
	}
	var state DashboardState
	if err := json.NewDecoder(response.Body).Decode(&state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	return response.StatusCode, state, ""
}

func routeDestinationFromState(t *testing.T, state DashboardState, channelID, webhookID string) Destination {
	t.Helper()
	for _, channel := range state.Config.Channels {
		if channel.ID != channelID {
			continue
		}
		for _, destination := range channel.Destinations {
			if destination.WebhookID == webhookID {
				return destination
			}
		}
	}
	t.Fatalf("destination %s/%s missing from state", channelID, webhookID)
	return Destination{}
}

func TestRouteOverridesHTTPRoundtrip(t *testing.T) {
	app, webhook := newRouteOverridesTestApp(t)
	server := newRouteOverridesTestServer(t, app)

	status, state, errMsg := putRouteOverrides(t, server, "channel1", webhook.ID, `{
		"filters": {
			"include_games": ["Music", "  music "],
			"exclude_titles": ["spoiler"],
			"min_viewers": 50,
			"quiet_start": "23:00",
			"quiet_end": "07:00",
			"allowed_days": [1, 1, 3]
		},
		"thread_id": "123456789012345678",
		"thread_name": "  Forum   {streamer} ",
		"username": "  RouteUser ",
		"avatar_url": " https://example.com/route.png ",
		"buttons": [{"label": " Watch ", "url": "{url}"}],
		"cleanup": {"mode": "edit", "expire_after_seconds": 120, "backfill_vod": true}
	}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, error = %q", status, errMsg)
	}
	destination := routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Filters == nil {
		t.Fatal("filters were not stored")
	}
	if !reflect.DeepEqual(destination.Filters.IncludeGames, []string{"Music"}) {
		t.Fatalf("include games = %#v", destination.Filters.IncludeGames)
	}
	if !reflect.DeepEqual(destination.Filters.ExcludeTitles, []string{"spoiler"}) || destination.Filters.MinViewers != 50 {
		t.Fatalf("filters = %+v", destination.Filters)
	}
	if destination.Filters.QuietStart != "23:00" || destination.Filters.QuietEnd != "07:00" {
		t.Fatalf("quiet hours = %+v", destination.Filters)
	}
	if !reflect.DeepEqual(destination.Filters.AllowedDays, []int{1, 3}) {
		t.Fatalf("allowed days = %#v", destination.Filters.AllowedDays)
	}
	if destination.ThreadID != "123456789012345678" || destination.ThreadName != "Forum {streamer}" {
		t.Fatalf("thread override = %+v", destination)
	}
	if destination.Username != "RouteUser" || destination.AvatarURL != "https://example.com/route.png" {
		t.Fatalf("identity override = %+v", destination)
	}
	if len(destination.Buttons) != 1 || destination.Buttons[0].Label != "Watch" || destination.Buttons[0].URL != "{url}" {
		t.Fatalf("buttons = %+v", destination.Buttons)
	}
	if destination.Cleanup == nil || destination.Cleanup.Mode != cleanupEdit ||
		destination.Cleanup.ExpireAfterSeconds != 120 || !destination.Cleanup.BackfillVOD ||
		destination.Cleanup.Template == nil {
		t.Fatalf("cleanup = %+v", destination.Cleanup)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"template": {"content": "Route {streamer}", "color": "#9146FF"}}`)
	if status != http.StatusOK {
		t.Fatalf("template update status = %d, error = %q", status, errMsg)
	}
	destination = routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Template == nil || destination.Template.Content != "Route {streamer}" {
		t.Fatalf("template = %+v", destination.Template)
	}
	if destination.Filters == nil || destination.ThreadID != "123456789012345678" ||
		destination.ThreadName != "Forum {streamer}" || destination.Username != "RouteUser" ||
		destination.AvatarURL != "https://example.com/route.png" || len(destination.Buttons) != 1 ||
		destination.Cleanup == nil {
		t.Fatalf("template update dropped route overrides: %+v", destination)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"clear_filters": true, "clear_cleanup": true}`)
	if status != http.StatusOK {
		t.Fatalf("clear status = %d, error = %q", status, errMsg)
	}
	destination = routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Filters != nil || destination.Cleanup != nil {
		t.Fatalf("filters/cleanup not cleared: %+v", destination)
	}
	if destination.Template == nil || destination.ThreadID != "123456789012345678" ||
		destination.ThreadName != "Forum {streamer}" || len(destination.Buttons) != 1 {
		t.Fatalf("clear flags dropped other overrides: %+v", destination)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"filters": {"min_viewers": 10}, "cleanup": {"mode": "delete"}}`)
	if status != http.StatusOK {
		t.Fatalf("restore status = %d, error = %q", status, errMsg)
	}
	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"template": null, "filters": null, "buttons": null, "cleanup": null}`)
	if status != http.StatusOK {
		t.Fatalf("null clear status = %d, error = %q", status, errMsg)
	}
	destination = routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Template != nil || destination.Filters != nil || destination.Buttons != nil || destination.Cleanup != nil {
		t.Fatalf("null values did not clear overrides: %+v", destination)
	}
	if destination.ThreadID != "123456789012345678" || destination.ThreadName != "Forum {streamer}" ||
		destination.Username != "RouteUser" || destination.AvatarURL != "https://example.com/route.png" {
		t.Fatalf("null fields cleared unrelated string overrides: %+v", destination)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"thread_id": "", "thread_name": "", "username": "", "avatar_url": ""}`)
	if status != http.StatusOK {
		t.Fatalf("empty string clear status = %d, error = %q", status, errMsg)
	}
	destination = routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.ThreadID != "" || destination.ThreadName != "" ||
		destination.Username != "" || destination.AvatarURL != "" {
		t.Fatalf("empty strings did not clear route overrides: %+v", destination)
	}
}

func TestRouteOverridesResetPreservesRuntimeState(t *testing.T) {
	app, webhook := newRouteOverridesTestApp(t)
	if err := app.mutateConfig(func(cfg *Config) error {
		destination := &cfg.Channels[0].Destinations[0]
		destination.LastStreamID = "stream-1"
		destination.LiveMessage = &LiveMessage{MessageID: "msg-1"}
		destination.Ended = &EndedRecord{MessageID: "ended-1", Mode: cleanupDelete}
		return nil
	}); err != nil {
		t.Fatalf("setup runtime state: %v", err)
	}
	server := newRouteOverridesTestServer(t, app)

	status, state, errMsg := putRouteOverrides(t, server, "channel1", webhook.ID, `{
		"template": {"content": "Route {streamer}", "color": "#9146FF"},
		"filters": {"min_viewers": 10},
		"thread_id": "123456789012345678",
		"thread_name": "Forum",
		"username": "User",
		"avatar_url": "https://example.com/a.png",
		"buttons": [{"label": "Watch", "url": "https://example.com"}],
		"cleanup": {"mode": "delete"}
	}`)
	if status != http.StatusOK {
		t.Fatalf("setup overrides status = %d, error = %q", status, errMsg)
	}
	before := routeDestinationFromState(t, state, "channel1", webhook.ID)

	status, _, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"reset": true, "template": {"content": "Other", "color": "#9146FF"}}`)
	if status != http.StatusBadRequest || !strings.Contains(errMsg, "reset cannot be combined with other route overrides") {
		t.Fatalf("combined reset status = %d, error = %q", status, errMsg)
	}
	unchanged := app.ConfigSnapshot().Channels[0].Destinations[0]
	unchanged = cloneDestinationForTest(unchanged)
	if !reflect.DeepEqual(unchanged, before) {
		t.Fatalf("rejected reset changed destination:\nbefore=%+v\nafter=%+v", before, unchanged)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID, `{"reset": true}`)
	if status != http.StatusOK {
		t.Fatalf("reset status = %d, error = %q", status, errMsg)
	}
	destination := routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Template != nil || destination.Filters != nil ||
		destination.ThreadID != "" || destination.ThreadName != "" ||
		destination.Username != "" || destination.AvatarURL != "" ||
		destination.Buttons != nil || destination.Cleanup != nil {
		t.Fatalf("reset did not clear route overrides: %+v", destination)
	}
	if destination.LastStreamID != "stream-1" || destination.LiveMessage == nil ||
		destination.LiveMessage.MessageID != "msg-1" || destination.Ended == nil ||
		destination.Ended.MessageID != "ended-1" {
		t.Fatalf("reset dropped runtime state: %+v", destination)
	}
}

func cloneDestinationForTest(destination Destination) Destination {
	if destination.Template != nil {
		template := cloneTemplate(*destination.Template)
		destination.Template = &template
	}
	if destination.Filters != nil {
		filters := *destination.Filters
		filters.IncludeGames = append([]string(nil), destination.Filters.IncludeGames...)
		filters.ExcludeGames = append([]string(nil), destination.Filters.ExcludeGames...)
		filters.IncludeTitles = append([]string(nil), destination.Filters.IncludeTitles...)
		filters.ExcludeTitles = append([]string(nil), destination.Filters.ExcludeTitles...)
		filters.AllowedDays = append([]int(nil), destination.Filters.AllowedDays...)
		destination.Filters = &filters
	}
	destination.Buttons = append([]TemplateButton(nil), destination.Buttons...)
	if destination.Cleanup != nil {
		cleanup := cloneCleanupSettings(*destination.Cleanup)
		destination.Cleanup = &cleanup
	}
	destination.LiveMessage = cloneLiveMessage(destination.LiveMessage)
	destination.Ended = cloneEndedRecord(destination.Ended)
	return destination
}

func TestRouteOverridesValidationRejectsWithoutMutation(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "cleanup backfill with delete",
			body:    `{"cleanup": {"mode": "delete", "backfill_vod": true}}`,
			wantErr: "VOD backfill requires the edit or post cleanup mode",
		},
		{
			name:    "cleanup expire too short",
			body:    `{"cleanup": {"mode": "delete", "expire_after_seconds": 30}}`,
			wantErr: "ended-message expiry must be between 60 seconds and 7 days",
		},
		{
			name:    "cleanup expire too long",
			body:    `{"cleanup": {"mode": "delete", "expire_after_seconds": 604801}}`,
			wantErr: "ended-message expiry must be between 60 seconds and 7 days",
		},
		{
			name:    "cleanup invalid mode",
			body:    `{"cleanup": {"mode": "invalid"}}`,
			wantErr: "cleanup must be off, delete, edit, or post",
		},
		{
			name:    "thread name too long",
			body:    fmt.Sprintf(`{"thread_name": %q}`, strings.Repeat("a", 101)),
			wantErr: "forum thread names must be 100 characters or fewer",
		},
		{
			name:    "thread id invalid",
			body:    `{"thread_id": "not-a-thread"}`,
			wantErr: "thread IDs are 17",
		},
		{
			name:    "username too long",
			body:    fmt.Sprintf(`{"username": %q}`, strings.Repeat("u", 81)),
			wantErr: "webhook names must be 80 characters or fewer",
		},
		{
			name:    "avatar invalid",
			body:    `{"avatar_url": "ftp://example.com/a.png"}`,
			wantErr: "avatar URLs must be a normal http(s) URL",
		},
		{
			name:    "filters invalid",
			body:    `{"filters": {"min_viewers": -1}}`,
			wantErr: "minimum viewers must be between",
		},
		{
			name:    "button invalid",
			body:    `{"buttons": [{"label": "Watch", "url": "not a url"}]}`,
			wantErr: "button URLs must be normal http(s) links",
		},
		{
			name:    "template invalid",
			body:    `{"template": {"content": "hi", "color": "bad"}}`,
			wantErr: "choose a six-digit hex color",
		},
		{
			name:    "reset combined",
			body:    `{"reset": true, "clear_filters": true}`,
			wantErr: "reset cannot be combined with other route overrides",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, webhook := newRouteOverridesTestApp(t)
			server := newRouteOverridesTestServer(t, app)
			before := app.ConfigSnapshot()
			status, _, errMsg := putRouteOverrides(t, server, "channel1", webhook.ID, tc.body)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (error %q)", status, errMsg)
			}
			if !strings.Contains(errMsg, tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", errMsg, tc.wantErr)
			}
			after := app.ConfigSnapshot()
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("rejected request mutated config:\nbefore=%+v\nafter=%+v", before, after)
			}
		})
	}
}

func TestRouteOverridesMissingTargets(t *testing.T) {
	app, webhook := newRouteOverridesTestApp(t)
	other := injectWebhook(t, app, "Other", "https://discord.com/api/webhooks/1234567891/abcdefghijklmnopqrstuvwxyz")
	server := newRouteOverridesTestServer(t, app)

	cases := []struct {
		name       string
		channelID  string
		webhookID  string
		wantStatus int
		wantErr    string
	}{
		{name: "missing channel", channelID: "missing", webhookID: webhook.ID, wantStatus: http.StatusNotFound, wantErr: "streamer not found"},
		{name: "missing destination", channelID: "channel1", webhookID: "missing", wantStatus: http.StatusNotFound, wantErr: "destination not found"},
		{name: "unconnected destination", channelID: "channel1", webhookID: other.ID, wantStatus: http.StatusBadRequest, wantErr: "this streamer is not connected to that destination"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, errMsg := putRouteOverrides(t, server, tc.channelID, tc.webhookID, `{"thread_name": "Forum"}`)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d (error %q)", status, tc.wantStatus, errMsg)
			}
			if !strings.Contains(errMsg, tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", errMsg, tc.wantErr)
			}
		})
	}
}

func TestRouteOverridesLegacyClearTemplate(t *testing.T) {
	app, webhook := newRouteOverridesTestApp(t)
	server := newRouteOverridesTestServer(t, app)

	status, state, errMsg := putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"template": {"content": "Route {streamer}", "color": "#9146FF"}, "thread_name": "Forum"}`)
	if status != http.StatusOK {
		t.Fatalf("setup status = %d, error = %q", status, errMsg)
	}
	destination := routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Template == nil || destination.ThreadName != "Forum" {
		t.Fatalf("setup destination = %+v", destination)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID, `{"clear": true}`)
	if status != http.StatusOK {
		t.Fatalf("legacy clear status = %d, error = %q", status, errMsg)
	}
	destination = routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Template != nil {
		t.Fatalf("legacy clear did not clear template: %+v", destination.Template)
	}
	if destination.ThreadName != "Forum" {
		t.Fatalf("legacy clear changed other overrides: %+v", destination)
	}

	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"template": {"content": "Route {streamer}", "color": "#9146FF"}}`)
	if status != http.StatusOK {
		t.Fatalf("set template status = %d, error = %q", status, errMsg)
	}
	status, state, errMsg = putRouteOverrides(t, server, "channel1", webhook.ID,
		`{"template": {"content": "Other", "color": "#9146FF"}, "clear": true}`)
	if status != http.StatusOK {
		t.Fatalf("legacy clear with template status = %d, error = %q", status, errMsg)
	}
	destination = routeDestinationFromState(t, state, "channel1", webhook.ID)
	if destination.Template != nil {
		t.Fatalf("legacy clear with template did not clear template: %+v", destination.Template)
	}
}
