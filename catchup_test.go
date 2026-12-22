package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type catchUpDiscordCapture struct {
	mu       sync.Mutex
	payloads []discordWebhookPayload
	queries  []url.Values
}

func (c *catchUpDiscordCapture) add(payload discordWebhookPayload, query url.Values) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.payloads = append(c.payloads, payload)
	c.queries = append(c.queries, query)
}

func (c *catchUpDiscordCapture) snapshot() ([]discordWebhookPayload, []url.Values) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]discordWebhookPayload(nil), c.payloads...), append([]url.Values(nil), c.queries...)
}

func newCatchUpDiscordCapture(t *testing.T) (*httptest.Server, *catchUpDiscordCapture) {
	t.Helper()
	capture := &catchUpDiscordCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		var payload discordWebhookPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode Discord payload: %v", err)
		}
		capture.add(payload, r.URL.Query())
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg-catchup"}`)
	}))
	t.Cleanup(server.Close)
	return server, capture
}

func catchUpAddChannel(t *testing.T, app *App, webhookID string) Channel {
	t.Helper()
	channel := Channel{
		ID:          newID(),
		Login:       "teststreamer",
		DisplayName: "TestStreamer",
		Enabled:     true,
		Destinations: []Destination{
			{WebhookID: webhookID},
		},
	}
	if err := app.mutateConfig(func(cfg *Config) error {
		cfg.Channels = append(cfg.Channels, channel)
		return nil
	}); err != nil {
		t.Fatalf("add catch-up channel: %v", err)
	}
	return channel
}

func catchUpSetMode(t *testing.T, app *App, mode string) {
	t.Helper()
	if err := app.mutateConfig(func(cfg *Config) error {
		cfg.Settings.CatchUpMissed = mode
		return nil
	}); err != nil {
		t.Fatalf("set catch-up mode: %v", err)
	}
}

func catchUpTestUser(login, display, broadcastID, title, game string, started time.Time, vodID string, live bool) *twitchUser {
	user := &twitchUser{
		Login:           login,
		DisplayName:     display,
		ProfileImageURL: "https://example.com/avatar.png",
		BannerImageURL:  "https://example.com/banner.png",
	}
	if broadcastID != "" {
		user.LastBroadcast = &twitchBroadcast{
			ID:        broadcastID,
			Title:     title,
			StartedAt: started.UTC().Format(time.RFC3339),
			Game:      twitchGame{ID: "1", Name: game, BoxArtURL: "https://example.com/box.png"},
		}
	}
	if live {
		user.Stream = &twitchStream{
			ID:              "live-stream",
			Title:           "Live right now",
			PreviewImageURL: "https://example.com/preview.jpg",
			ViewersCount:    25,
			CreatedAt:       started.UTC().Format(time.RFC3339),
			Game:            twitchGame{Name: game},
		}
	}
	if vodID != "" {
		user.Videos.Edges = append(user.Videos.Edges, struct {
			Node twitchVideo `json:"node"`
		}{Node: twitchVideo{ID: vodID}})
	}
	return user
}

func catchUpUseFetcher(app *App, user *twitchUser) *int {
	calls := 0
	app.catchUpFetcher = func(context.Context, string) (*twitchUser, error) {
		calls++
		return user, nil
	}
	return &calls
}

func catchUpPayloadField(payload discordWebhookPayload, name string) (discordField, bool) {
	if len(payload.Embeds) == 0 {
		return discordField{}, false
	}
	for _, field := range payload.Embeds[0].Fields {
		if field.Name == name {
			return field, true
		}
	}
	return discordField{}, false
}

func TestCatchUpOffModeNoOp(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newCatchUpDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	catchUpAddChannel(t, app, webhook.ID)
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-off", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod1", false)
	calls := catchUpUseFetcher(app, user)

	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("runCatchUpScan returned error: %v", err)
	}
	if *calls != 0 {
		t.Fatalf("fetches = %d, want 0 when catch-up is off", *calls)
	}
	payloads, _ := capture.snapshot()
	if len(payloads) != 0 {
		t.Fatalf("Discord posts = %d, want 0", len(payloads))
	}
	if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
		t.Fatalf("LastSeenBroadcastID = %q, want empty", cfg.Channels[0].LastSeenBroadcastID)
	}
}

func TestCatchUpNoteModeRecordsHistoryAndDedupe(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newCatchUpDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	channel := catchUpAddChannel(t, app, webhook.ID)
	catchUpSetMode(t, app, "note")
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-note", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod-note", false)
	calls := catchUpUseFetcher(app, user)

	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("runCatchUpScan returned error: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("fetches = %d, want 1", *calls)
	}
	payloads, _ := capture.snapshot()
	if len(payloads) != 0 {
		t.Fatalf("note mode posted to Discord: %d", len(payloads))
	}
	cfg := app.ConfigSnapshot()
	if cfg.Channels[0].LastSeenBroadcastID != "broadcast-note" {
		t.Fatalf("LastSeenBroadcastID = %q", cfg.Channels[0].LastSeenBroadcastID)
	}
	history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
	if len(history) != 1 {
		t.Fatalf("catch-up history entries = %d, want 1", len(history))
	}
	entry := history[0]
	if entry.Level != deliveryLevelInfo || entry.ChannelID != channel.ID || entry.ChannelLogin != "teststreamer" || entry.StreamID != "broadcast-note" {
		t.Fatalf("catch-up history entry = %+v", entry)
	}
	if !strings.Contains(entry.Reason, "missed stream while offline: Late Night Chat") {
		t.Fatalf("catch-up reason = %q", entry.Reason)
	}
	activity := app.StateSnapshot().Activity
	foundActivity := false
	for _, item := range activity {
		if strings.Contains(item.Message, "Missed stream from TestStreamer while offline: Late Night Chat") {
			foundActivity = true
			break
		}
	}
	if !foundActivity {
		t.Fatalf("missing catch-up activity: %+v", activity)
	}

	// A second scan fetches the identity again but must not record or post again.
	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("second runCatchUpScan returned error: %v", err)
	}
	if *calls != 2 {
		t.Fatalf("fetches after second scan = %d, want 2", *calls)
	}
	history, _ = app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
	if len(history) != 1 {
		t.Fatalf("catch-up history after second scan = %d, want 1", len(history))
	}
	payloads, _ = capture.snapshot()
	if len(payloads) != 0 {
		t.Fatalf("note mode posted on second scan: %d", len(payloads))
	}
}

func TestCatchUpPostModePostsRecapWithoutPings(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newCatchUpDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	if err := app.mutateConfig(func(cfg *Config) error {
		for i := range cfg.Webhooks {
			if cfg.Webhooks[i].ID == webhook.ID {
				cfg.Webhooks[i].TemplateVariants = []TemplateVariant{{
					Game:     "Just Chatting",
					Template: Template{Content: "variant content", Color: "#123456"},
				}}
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("set template variant: %v", err)
	}
	channel := catchUpAddChannel(t, app, webhook.ID)
	if err := app.mutateConfig(func(cfg *Config) error {
		destination := &cfg.Channels[0].Destinations[0]
		destination.Username = "RecapBot"
		destination.AvatarURL = "https://example.com/recap.png"
		destination.ThreadID = "123456789012345678"
		destination.ThreadName = "Should not create a forum thread"
		return nil
	}); err != nil {
		t.Fatalf("set destination overrides: %v", err)
	}
	catchUpSetMode(t, app, "post")
	started := time.Now().UTC().Add(-2 * time.Hour)
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-post", "Late Night Chat", "Just Chatting", started, "vod-post", false)
	calls := catchUpUseFetcher(app, user)

	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("runCatchUpScan returned error: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("fetches = %d, want 1", *calls)
	}
	payloads, queries := capture.snapshot()
	if len(payloads) != 1 {
		t.Fatalf("Discord posts = %d, want 1", len(payloads))
	}
	payload := payloads[0]
	if payload.Username != "RecapBot" || payload.AvatarURL != "https://example.com/recap.png" {
		t.Fatalf("identity override not applied: username=%q avatar=%q", payload.Username, payload.AvatarURL)
	}
	if !strings.Contains(payload.Content, "📼") || !strings.Contains(payload.Content, "TestStreamer") ||
		!strings.Contains(payload.Content, "Late Night Chat") || !strings.Contains(payload.Content, "went live while the notifier was offline") {
		t.Fatalf("catch-up content = %q", payload.Content)
	}
	if payload.AllowedMentions == nil || len(payload.AllowedMentions.Parse) != 0 || len(payload.AllowedMentions.Users) != 0 || len(payload.AllowedMentions.Roles) != 0 {
		t.Fatalf("catch-up allowed_mentions = %+v, want no pings", payload.AllowedMentions)
	}
	if len(payload.Embeds) != 1 {
		t.Fatalf("embeds = %d, want 1", len(payload.Embeds))
	}
	embed := payload.Embeds[0]
	if embed.Color != 0x123456 {
		t.Fatalf("embed color = %#x, want game variant color", embed.Color)
	}
	if embed.URL != "https://www.twitch.tv/teststreamer" {
		t.Fatalf("embed URL = %q", embed.URL)
	}
	if !strings.Contains(embed.Title, "Missed stream") || !strings.Contains(embed.Title, "Late Night Chat") {
		t.Fatalf("embed title = %q", embed.Title)
	}
	gameField, ok := catchUpPayloadField(payload, "Game")
	if !ok || gameField.Value != "Just Chatting" {
		t.Fatalf("game field = %+v, ok=%v", gameField, ok)
	}
	vodField, ok := catchUpPayloadField(payload, "VOD")
	if !ok || !strings.Contains(vodField.Value, "https://www.twitch.tv/videos/vod-post") {
		t.Fatalf("VOD field = %+v, ok=%v", vodField, ok)
	}
	liveField, ok := catchUpPayloadField(payload, "Last live")
	if !ok || !strings.HasPrefix(liveField.Value, "<t:") {
		t.Fatalf("last live field = %+v, ok=%v", liveField, ok)
	}
	if len(queries) != 1 || queries[0].Get("thread_id") != "123456789012345678" || queries[0].Get("thread_name") != "" {
		t.Fatalf("Discord query = %+v, want thread_id only", queries)
	}

	cfg := app.ConfigSnapshot()
	if cfg.Channels[0].LastSeenBroadcastID != "broadcast-post" {
		t.Fatalf("LastSeenBroadcastID = %q", cfg.Channels[0].LastSeenBroadcastID)
	}
	history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
	if len(history) != 1 {
		t.Fatalf("catch-up history entries = %d, want 1", len(history))
	}
	entry := history[0]
	if entry.Level != deliveryLevelSuccess || entry.ChannelID != channel.ID || entry.MessageID != "msg-catchup" || entry.WebhookLabel != "Community" || entry.StreamID != "broadcast-post" {
		t.Fatalf("catch-up history entry = %+v", entry)
	}

	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("second runCatchUpScan returned error: %v", err)
	}
	payloads, _ = capture.snapshot()
	if len(payloads) != 1 {
		t.Fatalf("Discord posts after second scan = %d, want 1", len(payloads))
	}
	history, _ = app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
	if len(history) != 1 {
		t.Fatalf("catch-up history after second scan = %d, want 1", len(history))
	}
}

func TestCatchUpDestinationTemplateOverrideWins(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newCatchUpDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	if err := app.mutateConfig(func(cfg *Config) error {
		for i := range cfg.Webhooks {
			if cfg.Webhooks[i].ID == webhook.ID {
				cfg.Webhooks[i].TemplateVariants = []TemplateVariant{{
					Game:     "Just Chatting",
					Template: Template{Content: "variant content", Color: "#123456"},
				}}
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("set template variant: %v", err)
	}
	catchUpAddChannel(t, app, webhook.ID)
	if err := app.mutateConfig(func(cfg *Config) error {
		cfg.Channels[0].Destinations[0].Template = &Template{Content: "destination content", Color: "#ABCDEF"}
		return nil
	}); err != nil {
		t.Fatalf("set destination template: %v", err)
	}
	catchUpSetMode(t, app, "post")
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-dest-template", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod-dest", false)
	catchUpUseFetcher(app, user)

	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("runCatchUpScan returned error: %v", err)
	}
	payloads, _ := capture.snapshot()
	if len(payloads) != 1 || len(payloads[0].Embeds) != 1 {
		t.Fatalf("payloads = %+v", payloads)
	}
	if payloads[0].Embeds[0].Color != 0xABCDEF {
		t.Fatalf("embed color = %#x, want destination override color", payloads[0].Embeds[0].Color)
	}
}

func TestCatchUpSkipsLivePausedOldAndSeen(t *testing.T) {
	started := time.Now().UTC().Add(-2 * time.Hour)
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-skip", "Late Night Chat", "Just Chatting", started, "vod-skip", false)

	run := func(t *testing.T, setup func(app *App, channel Channel), wantFetches int, fetchUser *twitchUser) (*App, *catchUpDiscordCapture) {
		t.Helper()
		app := newTestApp(t)
		discord, capture := newCatchUpDiscordCapture(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		channel := catchUpAddChannel(t, app, webhook.ID)
		catchUpSetMode(t, app, "post")
		if setup != nil {
			setup(app, channel)
		}
		if fetchUser == nil {
			fetchUser = user
		}
		catchUpUseFetcher(app, fetchUser)
		if err := app.runCatchUpScan(context.Background()); err != nil {
			t.Fatalf("runCatchUpScan returned error: %v", err)
		}
		payloads, _ := capture.snapshot()
		if len(payloads) != 0 {
			t.Fatalf("Discord posts = %d, want 0", len(payloads))
		}
		return app, capture
	}

	t.Run("live stream", func(t *testing.T) {
		live := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-skip", "Late Night Chat", "Just Chatting", started, "vod-skip", true)
		app, _ := run(t, nil, 0, live)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
			t.Fatalf("live channel was marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})

	t.Run("live status", func(t *testing.T) {
		app, _ := run(t, func(app *App, channel Channel) {
			app.mu.Lock()
			app.statuses[channel.ID] = ChannelStatus{Live: true}
			app.mu.Unlock()
		}, 0, nil)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
			t.Fatalf("live-status channel was marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})

	t.Run("paused", func(t *testing.T) {
		app, _ := run(t, func(app *App, channel Channel) {
			app.mu.Lock()
			app.cfg.Settings.Paused = true
			app.mu.Unlock()
		}, 0, nil)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
			t.Fatalf("paused channel was marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})

	t.Run("old broadcast", func(t *testing.T) {
		old := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-skip", "Old Stream", "Just Chatting", time.Now().UTC().Add(-13*time.Hour), "vod-skip", false)
		app, _ := run(t, nil, 0, old)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
			t.Fatalf("old broadcast was marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})

	t.Run("seen on channel", func(t *testing.T) {
		app, _ := run(t, func(app *App, channel Channel) {
			if err := app.mutateConfig(func(cfg *Config) error {
				cfg.Channels[0].LastSeenBroadcastID = "broadcast-skip"
				return nil
			}); err != nil {
				t.Fatalf("mark seen: %v", err)
			}
		}, 0, nil)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "broadcast-skip" {
			t.Fatalf("LastSeenBroadcastID = %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})

	t.Run("seen on destination", func(t *testing.T) {
		app, _ := run(t, func(app *App, channel Channel) {
			if err := app.mutateConfig(func(cfg *Config) error {
				cfg.Channels[0].Destinations[0].LastStreamID = "broadcast-skip"
				return nil
			}); err != nil {
				t.Fatalf("mark destination stream: %v", err)
			}
		}, 0, nil)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
			t.Fatalf("destination-seen broadcast was marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})

	t.Run("disabled channel", func(t *testing.T) {
		app, _ := run(t, func(app *App, channel Channel) {
			if err := app.mutateConfig(func(cfg *Config) error {
				cfg.Channels[0].Enabled = false
				return nil
			}); err != nil {
				t.Fatalf("disable channel: %v", err)
			}
		}, 0, nil)
		if cfg := app.ConfigSnapshot(); cfg.Channels[0].LastSeenBroadcastID != "" {
			t.Fatalf("disabled channel was marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
	})
}

func TestCatchUpFiltersAllow(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	info := StreamInfo{
		Title:     "Late Night Chat",
		Game:      "Just Chatting",
		StartedAt: now.Add(-2 * time.Hour),
		Viewers:   0,
	}
	cases := []struct {
		name    string
		filters StreamFilters
		want    bool
	}{
		{name: "no filters", filters: StreamFilters{}, want: true},
		{name: "excluded game", filters: StreamFilters{ExcludeGames: []string{"Just Chatting"}}, want: false},
		{name: "included game", filters: StreamFilters{IncludeGames: []string{"Just Chatting"}}, want: true},
		{name: "missing included game", filters: StreamFilters{IncludeGames: []string{"Minecraft"}}, want: false},
		{name: "excluded title", filters: StreamFilters{ExcludeTitles: []string{"Late Night"}}, want: false},
		{name: "included title", filters: StreamFilters{IncludeTitles: []string{"Night"}}, want: true},
		{name: "missing included title", filters: StreamFilters{IncludeTitles: []string{"Morning"}}, want: false},
		{name: "allowed day", filters: StreamFilters{AllowedDays: []int{int(now.Weekday())}}, want: true},
		{name: "disallowed day", filters: StreamFilters{AllowedDays: []int{int(now.AddDate(0, 0, 1).Weekday())}}, want: false},
		{name: "timing rules ignored", filters: StreamFilters{
			MinViewers:       1000,
			DelayMinutes:     60,
			QuietStart:       "00:00",
			QuietEnd:         "23:59",
			CooldownMinutes:  60,
			FirstStreamOfDay: true,
		}, want: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			allowed, reason := catchUpFiltersAllow(testCase.filters, info, now)
			if allowed != testCase.want {
				t.Fatalf("catchUpFiltersAllow = %v (%q), want %v", allowed, reason, testCase.want)
			}
		})
	}
}

func TestCatchUpRespectsChannelAndRouteFilters(t *testing.T) {
	t.Run("channel filter", func(t *testing.T) {
		app := newTestApp(t)
		discord, capture := newCatchUpDiscordCapture(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		catchUpAddChannel(t, app, webhook.ID)
		if err := app.mutateConfig(func(cfg *Config) error {
			cfg.Channels[0].Filters.ExcludeGames = []string{"Just Chatting"}
			return nil
		}); err != nil {
			t.Fatalf("set channel filter: %v", err)
		}
		catchUpSetMode(t, app, "post")
		user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-channel-filter", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod", false)
		catchUpUseFetcher(app, user)
		if err := app.runCatchUpScan(context.Background()); err != nil {
			t.Fatalf("runCatchUpScan returned error: %v", err)
		}
		payloads, _ := capture.snapshot()
		if len(payloads) != 0 {
			t.Fatalf("Discord posts = %d, want 0", len(payloads))
		}
		cfg := app.ConfigSnapshot()
		if cfg.Channels[0].LastSeenBroadcastID != "broadcast-channel-filter" {
			t.Fatalf("filtered catch-up was not marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
		history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
		if len(history) != 1 || !strings.Contains(history[0].Reason, "channel filter:") {
			t.Fatalf("channel filter history = %+v", history)
		}
	})

	t.Run("route filter", func(t *testing.T) {
		app := newTestApp(t)
		discord, capture := newCatchUpDiscordCapture(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		catchUpAddChannel(t, app, webhook.ID)
		if err := app.mutateConfig(func(cfg *Config) error {
			cfg.Channels[0].Destinations[0].Filters = &StreamFilters{IncludeGames: []string{"Minecraft"}}
			return nil
		}); err != nil {
			t.Fatalf("set route filter: %v", err)
		}
		catchUpSetMode(t, app, "post")
		user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-route-filter", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod", false)
		catchUpUseFetcher(app, user)
		if err := app.runCatchUpScan(context.Background()); err != nil {
			t.Fatalf("runCatchUpScan returned error: %v", err)
		}
		payloads, _ := capture.snapshot()
		if len(payloads) != 0 {
			t.Fatalf("Discord posts = %d, want 0", len(payloads))
		}
		cfg := app.ConfigSnapshot()
		if cfg.Channels[0].LastSeenBroadcastID != "broadcast-route-filter" {
			t.Fatalf("route-filtered catch-up was not marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
		}
		history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
		if len(history) != 1 || !strings.Contains(history[0].Reason, "route filter:") {
			t.Fatalf("route filter history = %+v", history)
		}
	})
}

func TestCatchUpMarksSeenEvenWhenPostingFails(t *testing.T) {
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Broken", "not-a-valid-url")
	catchUpAddChannel(t, app, webhook.ID)
	catchUpSetMode(t, app, "post")
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-fail", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod", false)
	catchUpUseFetcher(app, user)

	if err := app.runCatchUpScan(context.Background()); err != nil {
		t.Fatalf("runCatchUpScan returned error: %v", err)
	}
	cfg := app.ConfigSnapshot()
	if cfg.Channels[0].LastSeenBroadcastID != "broadcast-fail" {
		t.Fatalf("failed catch-up was not marked seen: %q", cfg.Channels[0].LastSeenBroadcastID)
	}
	history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
	if len(history) != 1 || history[0].Level != deliveryLevelError {
		t.Fatalf("failure history = %+v", history)
	}
}

func TestCatchUpStartupGateAndRuntimeEnable(t *testing.T) {
	app := newTestApp(t)
	discord, _ := newCatchUpDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	catchUpAddChannel(t, app, webhook.ID)
	catchUpSetMode(t, app, "note")
	user := catchUpTestUser("teststreamer", "TestStreamer", "broadcast-gate", "Late Night Chat", "Just Chatting", time.Now().UTC().Add(-2*time.Hour), "vod", false)
	calls := catchUpUseFetcher(app, user)

	// No successful check cycle yet: the monitor must wait.
	app.maybeRunCatchUpScan(context.Background())
	if *calls != 0 {
		t.Fatalf("fetches before first check = %d, want 0", *calls)
	}
	app.mu.Lock()
	app.lastCheck = time.Now()
	app.lastCheckSummary = CheckSummary{Channels: 1, Errors: 1}
	app.mu.Unlock()
	app.maybeRunCatchUpScan(context.Background())
	if *calls != 0 {
		t.Fatalf("fetches after failed check = %d, want 0", *calls)
	}
	app.mu.Lock()
	app.lastCheckSummary = CheckSummary{Channels: 1}
	app.lastCheckError = ""
	app.mu.Unlock()
	app.maybeRunCatchUpScan(context.Background())
	if *calls != 1 {
		t.Fatalf("fetches after successful check = %d, want 1", *calls)
	}
	app.maybeRunCatchUpScan(context.Background())
	if *calls != 1 {
		t.Fatalf("fetches after startup scan repeated = %d, want 1", *calls)
	}

	// Turning catch-up off and back on while running triggers another scan;
	// the stored broadcast ID keeps it a no-op for delivery.
	catchUpSetMode(t, app, "")
	app.maybeRunCatchUpScan(context.Background())
	catchUpSetMode(t, app, "note")
	app.maybeRunCatchUpScan(context.Background())
	if *calls != 2 {
		t.Fatalf("fetches after runtime re-enable = %d, want 2", *calls)
	}
	history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCatchUp})
	if len(history) != 1 {
		t.Fatalf("catch-up history after re-enable = %d, want 1", len(history))
	}
}
