package main

import (
	"strings"
	"testing"
	"time"
)

func bt2Template(content string) Template {
	return Template{Content: content, Color: "#9146FF"}
}

func TestRouteSettingsPrecedence(t *testing.T) {
	webhook := Webhook{
		Username:     "BaseUser",
		AvatarURL:    "https://example.com/base.png",
		ThreadID:     "111111111111111111",
		ThreadName:   "Base {streamer}",
		Template:     bt2Template("Base {title}"),
		Buttons:      []TemplateButton{{Label: "Base", URL: "https://example.com/base"}},
		Cleanup:      CleanupSettings{Mode: cleanupDelete},
		MentionRules: &MentionRules{Policy: "none", CooldownMinutes: 5},
		TemplateVariants: []TemplateVariant{
			{Game: "Just Chatting", Template: bt2Template("Chat {title}")},
			{Game: "Music", Template: bt2Template("Music {title}")},
		},
	}

	t.Run("webhook defaults", func(t *testing.T) {
		route := routeSettingsFor(Destination{}, webhook, "Just Chatting")
		if route.Username != "BaseUser" || route.AvatarURL != "https://example.com/base.png" {
			t.Fatalf("identity = %+v", route)
		}
		if route.ThreadID != "111111111111111111" || route.ThreadName != "Base {streamer}" {
			t.Fatalf("thread = %+v", route)
		}
		if route.Template.Content != "Chat {title}" {
			t.Fatalf("variant template = %+v", route.Template)
		}
		if len(route.Buttons) != 1 || route.Buttons[0].Label != "Base" {
			t.Fatalf("buttons = %+v", route.Buttons)
		}
		if route.Cleanup.Mode != cleanupDelete {
			t.Fatalf("cleanup = %+v", route.Cleanup)
		}
		if route.MentionRules == nil || route.MentionRules.Policy != "none" || route.MentionRules.CooldownMinutes != 5 {
			t.Fatalf("mention rules = %+v", route.MentionRules)
		}
	})

	t.Run("unknown game uses base template", func(t *testing.T) {
		route := routeSettingsFor(Destination{}, webhook, "Art")
		if route.Template.Content != "Base {title}" {
			t.Fatalf("template = %+v", route.Template)
		}
		route = routeSettingsFor(Destination{}, webhook)
		if route.Template.Content != "Base {title}" {
			t.Fatalf("no game template = %+v", route.Template)
		}
	})

	t.Run("route overrides win", func(t *testing.T) {
		routeTemplate := bt2Template("Route {title}")
		destination := Destination{
			Username:   "RouteUser",
			AvatarURL:  "https://example.com/route.png",
			ThreadID:   "222222222222222222",
			ThreadName: "Route {streamer}",
			Template:   &routeTemplate,
			Buttons:    []TemplateButton{{Label: "Route", URL: "https://example.com/route"}},
			Cleanup:    &CleanupSettings{Mode: cleanupEdit, ExpireAfterSeconds: 120},
		}
		route := routeSettingsFor(destination, webhook, "Music")
		if route.Username != "RouteUser" || route.AvatarURL != "https://example.com/route.png" {
			t.Fatalf("identity = %+v", route)
		}
		if route.ThreadID != "222222222222222222" || route.ThreadName != "Route {streamer}" {
			t.Fatalf("thread = %+v", route)
		}
		if route.Template.Content != "Route {title}" {
			t.Fatalf("route template should beat variant: %+v", route.Template)
		}
		if len(route.Buttons) != 1 || route.Buttons[0].Label != "Route" {
			t.Fatalf("buttons = %+v", route.Buttons)
		}
		if route.Cleanup.Mode != cleanupEdit {
			t.Fatalf("cleanup = %+v", route.Cleanup)
		}
		if route.MentionRules == nil || route.MentionRules.Policy != "none" {
			t.Fatalf("mention rules = %+v", route.MentionRules)
		}
	})

	t.Run("variant case insensitive and trims game", func(t *testing.T) {
		w := webhook
		w.TemplateVariants = []TemplateVariant{{Game: "  just chatting ", Template: bt2Template("Chat {title}")}}
		route := routeSettingsFor(Destination{}, w, "JUST CHATTING")
		if route.Template.Content != "Chat {title}" {
			t.Fatalf("template = %+v", route.Template)
		}
	})
}

func TestMatchStreamFilters(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.Local)
	info := StreamInfo{
		StreamID:  "stream-1",
		Title:     "Chill hangout",
		Game:      "Just Chatting",
		Viewers:   50,
		Live:      true,
		StartedAt: now.Add(-30 * time.Minute),
	}
	cases := []struct {
		name       string
		filters    StreamFilters
		info       StreamInfo
		now        time.Time
		lastAlert  time.Time
		wantOK     bool
		wantReason string
	}{
		{name: "no filters allows", wantOK: true},
		{name: "min viewers rejects", filters: StreamFilters{MinViewers: 100}, wantReason: "at least"},
		{name: "min viewers allows exact", filters: StreamFilters{MinViewers: 50}, wantOK: true},
		{name: "delay rejects", filters: StreamFilters{DelayMinutes: 60}, wantReason: "delay"},
		{name: "delay allows after", filters: StreamFilters{DelayMinutes: 30}, info: func() StreamInfo { i := info; i.StartedAt = now.Add(-31 * time.Minute); return i }(), wantOK: true},
		{name: "allowed days rejects", filters: StreamFilters{AllowedDays: []int{int(time.Monday)}}, wantReason: "allowed day"},
		{name: "allowed days allows today", filters: StreamFilters{AllowedDays: []int{int(now.Weekday())}}, wantOK: true},
		{name: "excluded game", filters: StreamFilters{ExcludeGames: []string{"just chatting"}}, wantReason: "excluded game"},
		{name: "include game missing", filters: StreamFilters{IncludeGames: []string{"Music"}}, wantReason: "include list"},
		{name: "include game matches", filters: StreamFilters{IncludeGames: []string{"JUST CHATTING"}}, wantOK: true},
		{name: "excluded title", filters: StreamFilters{ExcludeTitles: []string{"chill"}}, wantReason: "excluded keyword"},
		{name: "include title missing", filters: StreamFilters{IncludeTitles: []string{"ranked"}}, wantReason: "included keyword"},
		{name: "include title matches", filters: StreamFilters{IncludeTitles: []string{"HANG"}}, wantOK: true},
		{name: "cooldown active", filters: StreamFilters{CooldownMinutes: 30}, lastAlert: now.Add(-10 * time.Minute), wantReason: "cooldown"},
		{name: "cooldown elapsed", filters: StreamFilters{CooldownMinutes: 30}, lastAlert: now.Add(-40 * time.Minute), wantOK: true},
		{name: "first of day rejects same day", filters: StreamFilters{FirstStreamOfDay: true}, lastAlert: now.Add(-2 * time.Hour), wantReason: "first stream of the day"},
		{name: "first of day allows previous day", filters: StreamFilters{FirstStreamOfDay: true}, lastAlert: now.AddDate(0, 0, -1), wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.info
			if input.StreamID == "" {
				input = info
			}
			inputNow := tc.now
			if inputNow.IsZero() {
				inputNow = now
			}
			ok, reason := MatchStreamFilters(tc.filters, input, inputNow, tc.lastAlert)
			if ok != tc.wantOK {
				t.Fatalf("MatchStreamFilters = (%v, %q), want ok=%v", ok, reason, tc.wantOK)
			}
			if !tc.wantOK && !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason = %q, want substring %q", reason, tc.wantReason)
			}
		})
	}
}

func TestMatchRouteFilters(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.Local)
	info := StreamInfo{
		StreamID: "stream-1",
		Title:    "Chill hangout",
		Game:     "Just Chatting",
		Viewers:  50,
		Live:     true,
	}
	channel := Channel{ID: "c1", LastAlertAt: now.Add(-5 * time.Minute).UTC().Format(time.RFC3339), LastAlertDate: now.Local().Format("2006-01-02")}

	cases := []struct {
		name       string
		channel    Channel
		filters    *StreamFilters
		info       StreamInfo
		wantOK     bool
		wantReason string
	}{
		{name: "nil route filter allows", channel: channel, filters: nil, info: info, wantOK: true},
		{name: "excluded game rejects", channel: channel, filters: &StreamFilters{ExcludeGames: []string{"just chatting"}}, info: info, wantReason: "excluded game"},
		{name: "min viewers rejects", channel: channel, filters: &StreamFilters{MinViewers: 100}, info: info, wantReason: "at least"},
		{name: "allowed route filter", channel: channel, filters: &StreamFilters{IncludeGames: []string{"Just Chatting"}, MinViewers: 40}, info: info, wantOK: true},
		{name: "route cooldown uses channel ping time", channel: channel, filters: &StreamFilters{CooldownMinutes: 30}, info: info, wantReason: "cooldown"},
		{name: "route cooldown elapsed", channel: channel, filters: &StreamFilters{CooldownMinutes: 2}, info: info, wantOK: true},
		{name: "route first of day uses channel date", channel: channel, filters: &StreamFilters{FirstStreamOfDay: true}, info: info, wantReason: "first stream of the day"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, reason := MatchRouteFilters(tc.channel, Destination{Filters: tc.filters}, tc.info, now)
			if ok != tc.wantOK {
				t.Fatalf("MatchRouteFilters = (%v, %q), want ok=%v", ok, reason, tc.wantOK)
			}
			if !tc.wantOK && !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason = %q, want substring %q", reason, tc.wantReason)
			}
		})
	}
}
