package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type bt1DiscordCall struct {
	Method  string
	Path    string
	Query   url.Values
	Payload discordWebhookPayload
}

type bt1DiscordRecorder struct {
	mu            sync.Mutex
	calls         []bt1DiscordCall
	nextChannelID string
}

func (r *bt1DiscordRecorder) snapshot() []bt1DiscordCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := make([]bt1DiscordCall, len(r.calls))
	copy(calls, r.calls)
	return calls
}

func (r *bt1DiscordRecorder) setChannelID(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextChannelID = id
}

func bt1NewDiscordServer(t *testing.T) (*httptest.Server, *bt1DiscordRecorder) {
	t.Helper()
	recorder := &bt1DiscordRecorder{nextChannelID: "987654321098765432"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload discordWebhookPayload
		if len(body) > 0 && r.Method != http.MethodDelete {
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Errorf("decode Discord payload: %v", err)
			}
		}
		query, _ := url.ParseQuery(r.URL.RawQuery)
		recorder.mu.Lock()
		recorder.calls = append(recorder.calls, bt1DiscordCall{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   query,
			Payload: payload,
		})
		channelID := recorder.nextChannelID
		recorder.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost:
			_, _ = io.WriteString(w, fmt.Sprintf(`{"id":"123456789012345678","channel_id":"%s"}`, channelID))
		default:
			_, _ = io.WriteString(w, `{"id":"123456789012345678","channel_id":"`+channelID+`"}`)
		}
	}))
	t.Cleanup(server.Close)
	return server, recorder
}

type bt1TwitchBody struct {
	mu   sync.Mutex
	body string
}

func (b *bt1TwitchBody) set(body string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.body = body
}

func (b *bt1TwitchBody) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.body
}

func bt1NewMutableTwitch(t *testing.T, initial string) *bt1TwitchBody {
	t.Helper()
	holder := &bt1TwitchBody{body: initial}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode Twitch request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		if logins := twitchRequestLogins(request.Query); len(logins) > 0 {
			_, _ = io.WriteString(w, twitchBatchTestBody(holder.get(), logins))
			return
		}
		if request.Variables["login"] != "" {
			_, _ = io.WriteString(w, holder.get())
			return
		}
		_, _ = io.WriteString(w, `{"data":{}}`)
	}))
	t.Cleanup(server.Close)
	setTwitchTestURL(t, server)
	return holder
}

func bt1TwitchJSON(live bool, streamID, title, game string, viewers int, vodID string) string {
	stream := "null"
	if live {
		stream = fmt.Sprintf(`{
			"id": %q,
			"title": %q,
			"previewImageURL": "https://example.com/preview.jpg",
			"viewersCount": %d,
			"createdAt": "2026-12-22T10:00:00Z",
			"game": {"name": %q}
		}`, streamID, title, viewers, game)
	}
	videoEdges := "[]"
	if vodID != "" {
		videoEdges = fmt.Sprintf(`[{"node":{"id":%q}}]`, vodID)
	}
	return fmt.Sprintf(`{
		"data": {
			"user": {
				"login": "teststreamer",
				"displayName": "TestStreamer",
				"profileImageURL": "https://example.com/avatar.png",
				"bannerImageURL": "https://example.com/banner.png",
				"stream": %s,
				"lastBroadcast": {
					"id": "316308419689",
					"title": "Previous broadcast",
					"startedAt": "2026-12-21T09:00:00Z",
					"game": {"id": "26936", "name": "Music", "boxArtURL": "https://example.com/music.jpg"}
				},
				"videos": {"edges": %s}
			}
		}
	}`, stream, videoEdges)
}

func bt1MutateConfig(t *testing.T, app *App, fn func(cfg *Config)) {
	t.Helper()
	if err := app.mutateConfig(func(cfg *Config) error {
		fn(cfg)
		return nil
	}); err != nil {
		t.Fatalf("mutateConfig returned error: %v", err)
	}
}

func bt1MutateWebhook(t *testing.T, app *App, webhookID string, fn func(webhook *Webhook)) {
	t.Helper()
	bt1MutateConfig(t, app, func(cfg *Config) {
		for index := range cfg.Webhooks {
			if cfg.Webhooks[index].ID == webhookID {
				fn(&cfg.Webhooks[index])
				return
			}
		}
		t.Fatalf("webhook %q not found", webhookID)
	})
}

func bt1MutateDestination(t *testing.T, app *App, webhookID string, fn func(destination *Destination)) {
	t.Helper()
	bt1MutateConfig(t, app, func(cfg *Config) {
		for channelIndex := range cfg.Channels {
			for destinationIndex := range cfg.Channels[channelIndex].Destinations {
				destination := &cfg.Channels[channelIndex].Destinations[destinationIndex]
				if destination.WebhookID == webhookID {
					fn(destination)
					return
				}
			}
		}
		t.Fatalf("destination for webhook %q not found", webhookID)
	})
}

func bt1SetupChannel(t *testing.T, app *App) Channel {
	t.Helper()
	channel, err := app.AddChannelContext(context.Background(), "teststreamer")
	if err != nil {
		t.Fatalf("AddChannelContext returned error: %v", err)
	}
	return channel
}

func bt1RunCheck(t *testing.T, app *App) CheckSummary {
	t.Helper()
	summary, err := app.RunCheckNow(context.Background())
	if err != nil {
		t.Fatalf("RunCheckNow returned error: %v", err)
	}
	return summary
}

func bt1Destination(t *testing.T, app *App, channelID, webhookID string) Destination {
	t.Helper()
	cfg := app.ConfigSnapshot()
	for _, channel := range cfg.Channels {
		if channel.ID != channelID {
			continue
		}
		for _, destination := range channel.Destinations {
			if destination.WebhookID == webhookID {
				return destination
			}
		}
	}
	t.Fatalf("destination %s/%s not found", channelID, webhookID)
	return Destination{}
}

func bt1CallPathHasMessage(call bt1DiscordCall, messageID string) bool {
	return strings.HasSuffix(call.Path, "/messages/"+messageID)
}

func TestDeliveryTiersForumThreadFlow(t *testing.T) {
	t.Run("creates forum thread and edits inside it", func(t *testing.T) {
		body := bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Forum", discord.URL+"/api/webhooks/1/token")
		channel := bt1SetupChannel(t, app)
		bt1MutateConfig(t, app, func(cfg *Config) {
			for index := range cfg.Webhooks {
				if cfg.Webhooks[index].ID == webhook.ID {
					cfg.Webhooks[index].ThreadName = "Live: {streamer} — {title}"
					cfg.Webhooks[index].UpdateOnChange = true
				}
			}
		})

		summary := bt1RunCheck(t, app)
		calls := recorder.snapshot()
		if len(calls) != 1 {
			t.Fatalf("calls = %d, want 1, summary=%+v", len(calls), summary)
		}
		if calls[0].Method != http.MethodPost || calls[0].Query.Get("wait") != "true" {
			t.Fatalf("first call = %+v", calls[0])
		}
		if got := calls[0].Query.Get("thread_name"); got != "Live: TestStreamer — Testing the live notifier" {
			t.Fatalf("thread_name = %q", got)
		}
		if calls[0].Query.Get("thread_id") != "" {
			t.Fatalf("unexpected thread_id on forum post: %q", calls[0].Query.Get("thread_id"))
		}
		destination := bt1Destination(t, app, channel.ID, webhook.ID)
		if destination.LiveMessage == nil || destination.LiveMessage.ThreadID != "987654321098765432" {
			t.Fatalf("live message = %+v", destination.LiveMessage)
		}

		body.set(bt1TwitchJSON(true, "319913347671", "Testing the edit", "Just Chatting", 42, ""))
		summary = bt1RunCheck(t, app)
		calls = recorder.snapshot()
		if len(calls) != 2 {
			t.Fatalf("calls after edit = %d, want 2, summary=%+v", len(calls), summary)
		}
		edit := calls[1]
		if edit.Method != http.MethodPatch || !bt1CallPathHasMessage(edit, "123456789012345678") {
			t.Fatalf("edit call = %+v", edit)
		}
		if got := edit.Query.Get("thread_id"); got != "987654321098765432" {
			t.Fatalf("edit thread_id = %q", got)
		}
	})

	t.Run("route thread name and explicit thread id precedence", func(t *testing.T) {
		cases := []struct {
			name           string
			webhookThread  string
			destThreadName string
			destThreadID   string
			wantThreadName string
			wantThreadID   string
		}{
			{
				name:           "route thread name overrides webhook",
				webhookThread:  "Base {streamer}",
				destThreadName: "Route {streamer}",
				wantThreadName: "Route TestStreamer",
				wantThreadID:   "987654321098765432",
			},
			{
				name:           "explicit thread id skips forum creation",
				webhookThread:  "Base {streamer}",
				destThreadName: "Ignored {streamer}",
				destThreadID:   "111111111111111111",
				wantThreadID:   "111111111111111111",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
				discord, recorder := bt1NewDiscordServer(t)
				app := newTestApp(t)
				webhook := injectWebhook(t, app, "Forum", discord.URL+"/api/webhooks/1/token")
				channel := bt1SetupChannel(t, app)
				bt1MutateConfig(t, app, func(cfg *Config) {
					cfg.Webhooks[0].ThreadName = tc.webhookThread
					for channelIndex := range cfg.Channels {
						for destinationIndex := range cfg.Channels[channelIndex].Destinations {
							destination := &cfg.Channels[channelIndex].Destinations[destinationIndex]
							destination.ThreadName = tc.destThreadName
							destination.ThreadID = tc.destThreadID
						}
					}
				})

				bt1RunCheck(t, app)
				calls := recorder.snapshot()
				if len(calls) != 1 || calls[0].Method != http.MethodPost {
					t.Fatalf("calls = %+v", calls)
				}
				if got := calls[0].Query.Get("thread_name"); got != tc.wantThreadName {
					t.Fatalf("thread_name = %q, want %q", got, tc.wantThreadName)
				}
				if got := calls[0].Query.Get("thread_id"); got != tc.destThreadID {
					t.Fatalf("thread_id = %q, want %q", got, tc.destThreadID)
				}
				if tc.destThreadID != "" && calls[0].Query.Get("thread_name") != "" {
					t.Fatalf("explicit thread post should not send thread_name: %q", calls[0].Query.Get("thread_name"))
				}
				destination := bt1Destination(t, app, channel.ID, webhook.ID)
				if destination.LiveMessage == nil || destination.LiveMessage.ThreadID != tc.wantThreadID {
					t.Fatalf("live message = %+v, want thread %q", destination.LiveMessage, tc.wantThreadID)
				}
			})
		}
	})
}

func TestDeliveryTiersTemplateVariantsAndRouteFilters(t *testing.T) {
	t.Run("game variant is used when no route template is set", func(t *testing.T) {
		bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		bt1SetupChannel(t, app)
		base := defaultTemplate()
		base.Content = "Base {title}"
		variant := defaultTemplate()
		variant.Content = "Variant {title}"
		bt1MutateConfig(t, app, func(cfg *Config) {
			cfg.Webhooks[0].Template = base
			cfg.Webhooks[0].TemplateVariants = []TemplateVariant{{Game: " just chatting ", Template: variant}}
		})

		bt1RunCheck(t, app)
		calls := recorder.snapshot()
		if len(calls) != 1 {
			t.Fatalf("calls = %d, want 1", len(calls))
		}
		if got := calls[0].Payload.Content; got != "Variant Testing the live notifier" {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("route template overrides game variant", func(t *testing.T) {
		bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		bt1SetupChannel(t, app)
		base := defaultTemplate()
		base.Content = "Base {title}"
		variant := defaultTemplate()
		variant.Content = "Variant {title}"
		routeTemplate := defaultTemplate()
		routeTemplate.Content = "Route {title}"
		bt1MutateConfig(t, app, func(cfg *Config) {
			cfg.Webhooks[0].Template = base
			cfg.Webhooks[0].TemplateVariants = []TemplateVariant{{Game: "Just Chatting", Template: variant}}
			cfg.Channels[0].Destinations[0].Template = &routeTemplate
		})

		bt1RunCheck(t, app)
		calls := recorder.snapshot()
		if len(calls) != 1 {
			t.Fatalf("calls = %d, want 1", len(calls))
		}
		if got := calls[0].Payload.Content; got != "Route Testing the live notifier" {
			t.Fatalf("content = %q", got)
		}
	})

	t.Run("route filter rejection records filtered delivery", func(t *testing.T) {
		bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		channel := bt1SetupChannel(t, app)
		bt1MutateDestination(t, app, webhook.ID, func(destination *Destination) {
			destination.Filters = &StreamFilters{ExcludeGames: []string{"just chatting"}}
		})

		summary := bt1RunCheck(t, app)
		if len(recorder.snapshot()) != 0 {
			t.Fatalf("route filter should have skipped the webhook, got %+v", recorder.snapshot())
		}
		if summary.Posted != 0 {
			t.Fatalf("summary = %+v", summary)
		}
		entries, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindFiltered})
		if len(entries) != 1 {
			t.Fatalf("filtered history = %+v", entries)
		}
		if entries[0].ChannelID != channel.ID || !strings.Contains(entries[0].Reason, "route filter") || !strings.Contains(entries[0].Reason, "excluded game") {
			t.Fatalf("filtered entry = %+v", entries[0])
		}
		destination := bt1Destination(t, app, channel.ID, webhook.ID)
		if destination.LastStreamID != "" {
			t.Fatalf("rejected route should not mark a post: %+v", destination)
		}
	})

	t.Run("route filter that allows the stream still posts", func(t *testing.T) {
		bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		bt1SetupChannel(t, app)
		bt1MutateDestination(t, app, webhook.ID, func(destination *Destination) {
			destination.Filters = &StreamFilters{IncludeGames: []string{"Just Chatting"}, MinViewers: 40}
		})

		bt1RunCheck(t, app)
		if len(recorder.snapshot()) != 1 {
			t.Fatalf("calls = %+v", recorder.snapshot())
		}
	})
}

func TestDeliveryTiersUpdateOnChange(t *testing.T) {
	body := bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Title One", "Just Chatting", 42, ""))
	discord, recorder := bt1NewDiscordServer(t)
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	bt1SetupChannel(t, app)
	base := defaultTemplate()
	base.Content = "Base {title} ({game})"
	musicVariant := defaultTemplate()
	musicVariant.Content = "Music: {title} ({game})"
	bt1MutateWebhook(t, app, webhook.ID, func(webhook *Webhook) {
		webhook.UpdateOnChange = true
		webhook.Template = base
		webhook.TemplateVariants = []TemplateVariant{{Game: "Music", Template: musicVariant}}
	})

	bt1RunCheck(t, app)
	calls := recorder.snapshot()
	if len(calls) != 1 || calls[0].Payload.Content != "Base Title One (Just Chatting)" {
		t.Fatalf("initial call = %+v", calls)
	}

	bt1RunCheck(t, app)
	if calls = recorder.snapshot(); len(calls) != 1 {
		t.Fatalf("unchanged stream should not edit, calls = %d", len(calls))
	}

	body.set(bt1TwitchJSON(true, "319913347671", "Title Two", "Just Chatting", 42, ""))
	bt1RunCheck(t, app)
	calls = recorder.snapshot()
	if len(calls) != 2 {
		t.Fatalf("title change calls = %d, want 2", len(calls))
	}
	if calls[1].Method != http.MethodPatch || !bt1CallPathHasMessage(calls[1], "123456789012345678") {
		t.Fatalf("title edit call = %+v", calls[1])
	}
	if got := calls[1].Payload.Content; got != "Base Title Two (Just Chatting)" {
		t.Fatalf("title edit content = %q", got)
	}
	if calls[1].Payload.AllowedMentions == nil || len(calls[1].Payload.AllowedMentions.Parse) != 0 {
		t.Fatalf("edit should disable mentions: %+v", calls[1].Payload.AllowedMentions)
	}

	bt1RunCheck(t, app)
	if calls = recorder.snapshot(); len(calls) != 2 {
		t.Fatalf("snapshot did not persist; calls = %d, want 2", len(calls))
	}

	body.set(bt1TwitchJSON(true, "319913347671", "Final", "Music", 42, ""))
	bt1RunCheck(t, app)
	calls = recorder.snapshot()
	if len(calls) != 3 {
		t.Fatalf("game change calls = %d, want 3", len(calls))
	}
	if got := calls[2].Payload.Content; got != "Music: Final (Music)" {
		t.Fatalf("game edit content = %q", got)
	}

	// A restart reloads the stored snapshot, so the same status is not edited
	// again.
	reloaded, err := NewApp(app.configPath)
	if err != nil {
		t.Fatalf("NewApp reload returned error: %v", err)
	}
	reloaded.enableAutoCheck = false
	bt1RunCheck(t, reloaded)
	if calls = recorder.snapshot(); len(calls) != 3 {
		t.Fatalf("reloaded snapshot re-edited, calls = %d", len(calls))
	}
	cfg := reloaded.ConfigSnapshot()
	if got := cfg.Channels[0].Destinations[0].LiveMessage; got == nil || got.Title != "Final" || got.Game != "Music" {
		t.Fatalf("persisted live snapshot = %+v", got)
	}
}

func TestDeliveryTiersMentionPolicies(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.Local)
	today := now.Local().Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Local().Format("2006-01-02")
	pingOn := true

	template := Template{
		Content:      "Hi {discord_mention} {role_mentions} — {title}",
		EmbedTitle:   "{title}",
		Color:        "#9146FF",
		PingStreamer: &pingOn,
		PingRoles:    &pingOn,
	}
	info := StreamInfo{
		StreamID:  "stream-1",
		Streamer:  "TestStreamer",
		Title:     "Testing the live notifier",
		Game:      "Just Chatting",
		Live:      true,
		DiscordID: "123456789012345678",
	}
	const roleID = "234567890123456789"
	baseWebhook := Webhook{Label: "Community", RoleIDs: []string{roleID}, Template: template}

	cases := []struct {
		name          string
		rules         *MentionRules
		channel       Channel
		wantStreamer  bool
		wantRoles     bool
		allowEveryone bool
	}{
		{name: "legacy no rules", rules: nil, wantStreamer: true, wantRoles: true},
		{name: "policy none", rules: &MentionRules{Policy: "none"}},
		{name: "always allowed game", rules: &MentionRules{Policy: "always", Games: []string{" just chatting "}}, wantStreamer: true, wantRoles: true},
		{name: "always other game", rules: &MentionRules{Policy: "always", Games: []string{"Music"}}},
		{name: "always cooldown active", rules: &MentionRules{Policy: "always", CooldownMinutes: 10}, channel: Channel{LastPingAt: now.Add(-5 * time.Minute).UTC().Format(time.RFC3339)}},
		{name: "always cooldown elapsed", rules: &MentionRules{Policy: "always", CooldownMinutes: 10}, channel: Channel{LastPingAt: now.Add(-15 * time.Minute).UTC().Format(time.RFC3339)}, wantStreamer: true, wantRoles: true},
		{name: "first of day already pinged", rules: &MentionRules{Policy: "first_of_day"}, channel: Channel{LastPingDate: today}},
		{name: "first of day next day", rules: &MentionRules{Policy: "first_of_day"}, channel: Channel{LastPingDate: yesterday}, wantStreamer: true, wantRoles: true},
		{name: "allow everyone survives none", rules: &MentionRules{Policy: "none"}, allowEveryone: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			webhook := baseWebhook
			webhook.MentionRules = tc.rules
			tpl := template
			tpl.AllowEveryone = tc.allowEveryone
			webhook.Template = tpl
			plan := mentionPlanFor(webhook, tpl, info, tc.channel, now)
			if plan.Streamer != tc.wantStreamer || plan.Roles != tc.wantRoles {
				t.Fatalf("plan = %+v, want streamer=%v roles=%v", plan, tc.wantStreamer, tc.wantRoles)
			}
			content := renderMessageWithPlan(tpl.Content, info, webhook, tpl, now, plan)
			allowed := allowedMentionsForPlan(webhook, tpl, info, plan)
			userMention := "<@" + info.DiscordID + ">"
			roleMention := "<@&" + roleID + ">"
			if got := strings.Contains(content, userMention); got != tc.wantStreamer {
				t.Fatalf("content = %q, streamer mention present=%v want %v", content, got, tc.wantStreamer)
			}
			if got := strings.Contains(content, roleMention); got != tc.wantRoles {
				t.Fatalf("content = %q, role mention present=%v want %v", content, got, tc.wantRoles)
			}
			if tc.wantStreamer {
				if len(allowed.Users) != 1 || allowed.Users[0] != info.DiscordID {
					t.Fatalf("allowed users = %+v", allowed.Users)
				}
			} else if len(allowed.Users) != 0 {
				t.Fatalf("suppressed streamer still has allowed users: %+v", allowed.Users)
			}
			if tc.wantRoles {
				if len(allowed.Roles) != 1 || allowed.Roles[0] != roleID {
					t.Fatalf("allowed roles = %+v", allowed.Roles)
				}
			} else if len(allowed.Roles) != 0 {
				t.Fatalf("suppressed roles still allowed: %+v", allowed.Roles)
			}
			if tc.allowEveryone {
				if len(allowed.Parse) != 1 || allowed.Parse[0] != "everyone" {
					t.Fatalf("allowed parse = %+v", allowed.Parse)
				}
			} else if len(allowed.Parse) != 0 {
				t.Fatalf("unexpected parse = %+v", allowed.Parse)
			}
		})
	}

	t.Run("cooldown tracked across live checks", func(t *testing.T) {
		body := bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "First stream", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		channel := bt1SetupChannel(t, app)
		if err := app.SetChannelDiscordID(channel.ID, "123456789012345678"); err != nil {
			t.Fatalf("SetChannelDiscordID returned error: %v", err)
		}
		tpl := template
		bt1MutateWebhook(t, app, webhook.ID, func(webhook *Webhook) {
			webhook.Template = tpl
			webhook.RoleIDs = []string{roleID}
			webhook.MentionRules = &MentionRules{Policy: "always", CooldownMinutes: 60}
		})

		bt1RunCheck(t, app)
		calls := recorder.snapshot()
		if len(calls) != 1 {
			t.Fatalf("first check calls = %d", len(calls))
		}
		if !strings.Contains(calls[0].Payload.Content, "<@123456789012345678>") || !strings.Contains(calls[0].Payload.Content, "<@&"+roleID+">") {
			t.Fatalf("first payload content = %q", calls[0].Payload.Content)
		}
		cfg := app.ConfigSnapshot()
		if cfg.Channels[0].LastPingDate == "" || cfg.Channels[0].LastPingAt == "" {
			t.Fatalf("channel ping timestamps not recorded: %+v", cfg.Channels[0])
		}

		body.set(bt1TwitchJSON(false, "", "", "", 0, ""))
		bt1RunCheck(t, app)
		body.set(bt1TwitchJSON(true, "400000000001", "Second stream", "Just Chatting", 10, ""))
		bt1RunCheck(t, app)
		calls = recorder.snapshot()
		if len(calls) != 2 {
			t.Fatalf("calls after second stream = %d, want 2", len(calls))
		}
		if strings.Contains(calls[1].Payload.Content, "<@123456789012345678>") || strings.Contains(calls[1].Payload.Content, "<@&"+roleID+">") {
			t.Fatalf("second payload should suppress mentions: %q", calls[1].Payload.Content)
		}
		if calls[1].Payload.AllowedMentions == nil || len(calls[1].Payload.AllowedMentions.Users) != 0 || len(calls[1].Payload.AllowedMentions.Roles) != 0 {
			t.Fatalf("second allowed mentions = %+v", calls[1].Payload.AllowedMentions)
		}
		after := app.ConfigSnapshot().Channels[0]
		if after.LastPingAt != cfg.Channels[0].LastPingAt {
			t.Fatalf("suppressed ping changed LastPingAt: %q -> %q", cfg.Channels[0].LastPingAt, after.LastPingAt)
		}
	})
}

func TestDeliveryTiersViewerMilestones(t *testing.T) {
	body := bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Milestone stream", "Just Chatting", 42, ""))
	discord, recorder := bt1NewDiscordServer(t)
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
	channel := bt1SetupChannel(t, app)
	bt1MutateWebhook(t, app, webhook.ID, func(webhook *Webhook) {
		webhook.ViewerMilestones = []int{50, 100}
	})

	bt1RunCheck(t, app)
	if calls := recorder.snapshot(); len(calls) != 1 {
		t.Fatalf("baseline check calls = %d, want 1", len(calls))
	}
	if got := bt1Destination(t, app, channel.ID, webhook.ID).LiveMessage; got == nil || len(got.MilestonesSent) != 0 {
		t.Fatalf("baseline live message = %+v", got)
	}

	body.set(bt1TwitchJSON(true, "319913347671", "Milestone stream", "Just Chatting", 45, ""))
	bt1RunCheck(t, app)
	if calls := recorder.snapshot(); len(calls) != 1 {
		t.Fatalf("no milestone crossed, calls = %d", len(calls))
	}

	body.set(bt1TwitchJSON(true, "319913347671", "Milestone stream", "Just Chatting", 60, ""))
	bt1RunCheck(t, app)
	calls := recorder.snapshot()
	if len(calls) != 2 {
		t.Fatalf("milestone check calls = %d, want 2", len(calls))
	}
	milestone := calls[1]
	if milestone.Method != http.MethodPost || len(milestone.Payload.Embeds) != 1 {
		t.Fatalf("milestone call = %+v", milestone)
	}
	if got := milestone.Payload.Embeds[0].Description; got != "🎉 TestStreamer just passed 50 viewers! (now 60)" {
		t.Fatalf("milestone text = %q", got)
	}
	if milestone.Payload.AllowedMentions == nil || len(milestone.Payload.AllowedMentions.Parse) != 0 || len(milestone.Payload.AllowedMentions.Users) != 0 {
		t.Fatalf("milestone should not ping: %+v", milestone.Payload.AllowedMentions)
	}
	if got := bt1Destination(t, app, channel.ID, webhook.ID).LiveMessage.MilestonesSent; fmt.Sprint(got) != "[50]" {
		t.Fatalf("milestones sent = %v", got)
	}

	bt1RunCheck(t, app)
	if calls = recorder.snapshot(); len(calls) != 2 {
		t.Fatalf("milestone re-fired, calls = %d", len(calls))
	}

	body.set(bt1TwitchJSON(true, "319913347671", "Milestone stream", "Just Chatting", 120, ""))
	bt1RunCheck(t, app)
	calls = recorder.snapshot()
	if len(calls) != 3 {
		t.Fatalf("second milestone check calls = %d, want 3", len(calls))
	}
	if got := calls[2].Payload.Embeds[0].Description; got != "🎉 TestStreamer just passed 100 viewers! (now 120)" {
		t.Fatalf("second milestone text = %q", got)
	}
	if got := bt1Destination(t, app, channel.ID, webhook.ID).LiveMessage.MilestonesSent; fmt.Sprint(got) != "[50 100]" {
		t.Fatalf("milestones sent = %v", got)
	}
	if entries, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindMilestone}); len(entries) != 2 {
		t.Fatalf("milestone history = %+v", entries)
	}
}

func TestDeliveryTiersEndedVODBackfillAndExpiry(t *testing.T) {
	t.Run("backfills VOD into edited ended message", func(t *testing.T) {
		body := bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		channel := bt1SetupChannel(t, app)
		endedTemplate := Template{Content: "Ended {title} VOD: {vod}", Color: "#9146FF"}
		bt1MutateWebhook(t, app, webhook.ID, func(webhook *Webhook) {
			webhook.Cleanup = CleanupSettings{Mode: cleanupEdit, Template: &endedTemplate, BackfillVOD: true}
		})

		bt1RunCheck(t, app)
		if calls := recorder.snapshot(); len(calls) != 1 {
			t.Fatalf("live calls = %+v", calls)
		}

		body.set(bt1TwitchJSON(false, "", "", "", 0, ""))
		bt1RunCheck(t, app)
		calls := recorder.snapshot()
		if len(calls) != 2 || calls[1].Method != http.MethodPatch {
			t.Fatalf("ended edit calls = %+v", calls)
		}
		if got := calls[1].Payload.Content; got != "Ended Testing the live notifier VOD: " {
			t.Fatalf("ended edit content = %q", got)
		}
		ended := bt1Destination(t, app, channel.ID, webhook.ID).Ended
		if ended == nil || !ended.VODPending || ended.Mode != cleanupEdit || ended.MessageID != "123456789012345678" {
			t.Fatalf("pending ended record = %+v", ended)
		}
		if ended.WebhookURL == "" || ended.Title != "Testing the live notifier" || ended.Game != "Just Chatting" || ended.EndedAt == "" {
			t.Fatalf("ended metadata = %+v", ended)
		}

		bt1RunCheck(t, app)
		ended = bt1Destination(t, app, channel.ID, webhook.ID).Ended
		if ended == nil || ended.Attempts != 1 || !ended.VODPending {
			t.Fatalf("pending retry record = %+v", ended)
		}
		if got := len(recorder.snapshot()); got != 2 {
			t.Fatalf("no VOD ready should not call Discord, calls = %d", got)
		}

		body.set(bt1TwitchJSON(false, "", "", "", 0, "987654321"))
		bt1RunCheck(t, app)
		calls = recorder.snapshot()
		if len(calls) != 3 || calls[2].Method != http.MethodPatch || !bt1CallPathHasMessage(calls[2], "123456789012345678") {
			t.Fatalf("backfill call = %+v", calls)
		}
		wantContent := "Ended Testing the live notifier VOD: https://www.twitch.tv/videos/987654321"
		if got := calls[2].Payload.Content; got != wantContent {
			t.Fatalf("backfill content = %q, want %q", got, wantContent)
		}
		ended = bt1Destination(t, app, channel.ID, webhook.ID).Ended
		if ended == nil || ended.VODPending || ended.MessageID != "123456789012345678" {
			t.Fatalf("backfilled ended record = %+v", ended)
		}
		entries, _ := app.history.List(10, DeliveryFilters{Query: "VOD backfill"})
		if len(entries) != 1 || entries[0].Kind != deliveryKindEdited || entries[0].MessageID != "123456789012345678" {
			t.Fatalf("backfill history = %+v", entries)
		}
	})

	t.Run("expires and deletes ended message", func(t *testing.T) {
		body := bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
		discord, recorder := bt1NewDiscordServer(t)
		app := newTestApp(t)
		webhook := injectWebhook(t, app, "Community", discord.URL+"/api/webhooks/1/token")
		channel := bt1SetupChannel(t, app)
		endedTemplate := Template{Content: "Ended {title}", Color: "#9146FF"}
		bt1MutateWebhook(t, app, webhook.ID, func(webhook *Webhook) {
			webhook.Cleanup = CleanupSettings{Mode: cleanupEdit, Template: &endedTemplate, ExpireAfterSeconds: 3600}
		})

		bt1RunCheck(t, app)
		body.set(bt1TwitchJSON(false, "", "", "", 0, ""))
		bt1RunCheck(t, app)
		ended := bt1Destination(t, app, channel.ID, webhook.ID).Ended
		if ended == nil || ended.ExpiresAt == "" || ended.VODPending || ended.MessageID != "123456789012345678" {
			t.Fatalf("ended record = %+v", ended)
		}
		endedAt, err := time.Parse(time.RFC3339, ended.EndedAt)
		if err != nil {
			t.Fatalf("EndedAt parse: %v", err)
		}
		expiresAt, err := time.Parse(time.RFC3339, ended.ExpiresAt)
		if err != nil {
			t.Fatalf("ExpiresAt parse: %v", err)
		}
		if expiresAt.Sub(endedAt) != time.Hour {
			t.Fatalf("expiry delta = %v, want 1h", expiresAt.Sub(endedAt))
		}

		past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
		bt1MutateDestination(t, app, webhook.ID, func(destination *Destination) {
			destination.Ended.ExpiresAt = past
		})
		bt1RunCheck(t, app)
		calls := recorder.snapshot()
		if len(calls) != 3 {
			t.Fatalf("calls after expiry = %+v", calls)
		}
		expireCall := calls[2]
		if expireCall.Method != http.MethodDelete || !bt1CallPathHasMessage(expireCall, "123456789012345678") {
			t.Fatalf("expire call = %+v", expireCall)
		}
		if got := bt1Destination(t, app, channel.ID, webhook.ID).Ended; got != nil {
			t.Fatalf("expired record should be cleared: %+v", got)
		}
		entries, _ := app.history.List(10, DeliveryFilters{Kind: deliveryKindCleaned})
		if len(entries) == 0 || !strings.Contains(entries[0].Reason, "expired") {
			t.Fatalf("expire history = %+v", entries)
		}
	})
}
