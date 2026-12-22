package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func addReminderTestChannel(app *App, webhookID string) Channel {
	channel := Channel{
		ID:          newID(),
		Login:       "teststreamer",
		DisplayName: "TestStreamer",
		Enabled:     true,
		Destinations: []Destination{
			{WebhookID: webhookID},
		},
	}
	app.mu.Lock()
	app.cfg.Channels = append(app.cfg.Channels, channel)
	app.mu.Unlock()
	return channel
}

func setWebhookReminderSettings(t *testing.T, app *App, webhookID string, minutes int, template *Template) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	for i := range app.cfg.Webhooks {
		if app.cfg.Webhooks[i].ID != webhookID {
			continue
		}
		app.cfg.Webhooks[i].ReminderMinutes = minutes
		app.cfg.Webhooks[i].ReminderTemplate = template
	}
}

func TestScheduleReminderSendsOnceAndDeduplicates(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	setWebhookReminderSettings(t, app, webhook.ID, 30, nil)
	channel := addReminderTestChannel(app, webhook.ID)

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	fetches := 0
	app.scheduleFetcher = func(_ context.Context, login string, _ time.Time) (*twitchScheduleSegment, error) {
		fetches++
		if login != "teststreamer" {
			t.Fatalf("login = %q", login)
		}
		return &twitchScheduleSegment{
			ID:      "seg-1",
			Title:   "Cozy stream",
			Game:    "Just Chatting",
			StartAt: now.Add(20 * time.Minute),
		}, nil
	}

	sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now)
	if sent != 1 {
		t.Fatalf("sent = %d, want 1", sent)
	}
	if capture.count() != 1 {
		t.Fatalf("Discord calls = %d, want 1", capture.count())
	}
	payload := capture.last()
	if !strings.Contains(payload.Content, "TestStreamer") || !strings.Contains(payload.Content, "Cozy stream") {
		t.Fatalf("reminder content = %q", payload.Content)
	}
	if len(payload.Embeds) == 0 || payload.Embeds[0].Title != "Cozy stream" {
		t.Fatalf("reminder embeds = %+v", payload.Embeds)
	}
	if payload.Embeds[0].URL != "https://www.twitch.tv/teststreamer" {
		t.Fatalf("reminder embed URL = %q", payload.Embeds[0].URL)
	}
	segments := app.ConfigSnapshot().Webhooks[0].RemindedSegments
	if len(segments) != 1 || segments[0] != "seg-1" {
		t.Fatalf("RemindedSegments = %v", segments)
	}
	history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindReminder})
	if len(history) == 0 || history[0].Kind != deliveryKindReminder {
		t.Fatalf("delivery history = %+v", history)
	}

	sent = app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now.Add(time.Minute))
	if sent != 0 || capture.count() != 1 {
		t.Fatalf("duplicate reminder sent: sent=%d calls=%d", sent, capture.count())
	}
	if fetches != 2 {
		t.Fatalf("fetches = %d", fetches)
	}
}

func TestScheduleReminderWindowTemplateAndFilters(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	channel := addReminderTestChannel(app, webhook.ID)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	segment := &twitchScheduleSegment{
		ID:      "seg-window",
		Title:   "Cozy stream",
		Game:    "Just Chatting",
		StartAt: now.Add(60 * time.Minute),
	}
	app.scheduleFetcher = func(context.Context, string, time.Time) (*twitchScheduleSegment, error) {
		return segment, nil
	}
	setWebhookReminderSettings(t, app, webhook.ID, 30, nil)
	if sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now); sent != 0 {
		t.Fatalf("reminder sent outside window: %d", sent)
	}

	custom := Template{
		Content:    "Upcoming {streamer}: {title} in {starts_in}",
		EmbedTitle: "{title}",
		Color:      "#9146FF",
	}
	setWebhookReminderSettings(t, app, webhook.ID, 30, &custom)
	segment.StartAt = now.Add(10 * time.Minute)
	sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now)
	if sent != 1 {
		t.Fatalf("sent with custom template = %d", sent)
	}
	if content := capture.last().Content; !strings.Contains(content, "Upcoming TestStreamer: Cozy stream in") {
		t.Fatalf("custom reminder content = %q", content)
	}

	setWebhookReminderSettings(t, app, webhook.ID, 30, nil)
	segment.ID = "seg-filtered"
	channel.Filters = StreamFilters{ExcludeGames: []string{"Just Chatting"}}
	if sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now); sent != 0 {
		t.Fatalf("channel filter did not suppress reminder: %d", sent)
	}
	channel.Filters = StreamFilters{}
	channel.Destinations[0].Filters = &StreamFilters{IncludeGames: []string{"Minecraft"}}
	if sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now); sent != 0 {
		t.Fatalf("destination filter did not suppress reminder: %d", sent)
	}
	channel.Destinations[0].Filters = nil
	if capture.count() != 1 {
		t.Fatalf("Discord calls = %d, want 1", capture.count())
	}
	if segments := app.ConfigSnapshot().Webhooks[0].RemindedSegments; len(segments) != 1 || segments[0] != "seg-window" {
		t.Fatalf("RemindedSegments = %v", segments)
	}
}

func TestScheduleReminderPausedAndInvalidWebhook(t *testing.T) {
	app := newTestApp(t)
	discord, capture := newDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	setWebhookReminderSettings(t, app, webhook.ID, 30, nil)
	channel := addReminderTestChannel(app, webhook.ID)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	fetches := 0
	app.scheduleFetcher = func(context.Context, string, time.Time) (*twitchScheduleSegment, error) {
		fetches++
		return &twitchScheduleSegment{ID: "seg", Title: "Title", StartAt: now.Add(10 * time.Minute)}, nil
	}

	app.mu.Lock()
	app.cfg.Settings.Paused = true
	app.mu.Unlock()
	if sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now); sent != 0 || fetches != 0 {
		t.Fatalf("paused reminder sent=%d fetches=%d", sent, fetches)
	}

	app.mu.Lock()
	app.cfg.Settings.Paused = false
	app.cfg.Webhooks[0].Invalid = true
	app.mu.Unlock()
	if sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now); sent != 0 || fetches != 0 {
		t.Fatalf("invalid webhook reminder sent=%d fetches=%d", sent, fetches)
	}
	if capture.count() != 0 {
		t.Fatalf("Discord calls = %d", capture.count())
	}
}

func TestScheduleReminderSkippedWhenLive(t *testing.T) {
	twitch := newTwitchTestServer(t, liveTwitchJSON)
	setTwitchTestURL(t, twitch)
	app := newTestApp(t)
	discord, capture := newDiscordCapture(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	setWebhookReminderSettings(t, app, webhook.ID, 30, nil)
	channel := addReminderTestChannel(app, webhook.ID)

	scheduleCalls := 0
	app.scheduleFetcher = func(context.Context, string, time.Time) (*twitchScheduleSegment, error) {
		scheduleCalls++
		return &twitchScheduleSegment{ID: "seg", Title: "Title", StartAt: time.Now().Add(10 * time.Minute)}, nil
	}
	summary, err := app.runCheckChannels(context.Background(), []Channel{channel}, app.ConfigSnapshot().Webhooks)
	if err != nil {
		t.Fatalf("runCheckChannels: %v", err)
	}
	if summary.Live != 1 || capture.count() != 1 {
		t.Fatalf("summary=%+v Discord calls=%d", summary, capture.count())
	}
	if scheduleCalls != 0 {
		t.Fatalf("schedule reminder checked while live: %d", scheduleCalls)
	}
}

func TestScheduleReminderFailureDoesNotMarkSegment(t *testing.T) {
	app := newTestApp(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	webhook := injectWebhook(t, app, "Broken", server.URL+"/api/webhooks/1/token")
	setWebhookReminderSettings(t, app, webhook.ID, 30, nil)
	channel := addReminderTestChannel(app, webhook.ID)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	app.scheduleFetcher = func(context.Context, string, time.Time) (*twitchScheduleSegment, error) {
		return &twitchScheduleSegment{ID: "seg-fail", Title: "Title", StartAt: now.Add(10 * time.Minute)}, nil
	}

	if sent := app.processScheduleReminders(context.Background(), channel, app.ConfigSnapshot().Webhooks, now); sent != 0 {
		t.Fatalf("sent = %d, want 0", sent)
	}
	if segments := app.ConfigSnapshot().Webhooks[0].RemindedSegments; len(segments) != 0 {
		t.Fatalf("RemindedSegments = %v, want empty after failure", segments)
	}
	if history, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindReminder}); len(history) == 0 || history[0].Kind != deliveryKindReminder || history[0].Level != deliveryLevelError {
		t.Fatalf("delivery history = %+v", history)
	}
}
