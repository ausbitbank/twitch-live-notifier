package main

import (
	"testing"
	"time"
)

func TestPollingPolicyIntervals(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	liveChannel := Channel{ID: "live", Login: "live", Enabled: true}
	recentChannel := Channel{ID: "recent", Login: "recent", Enabled: true}
	offlineChannel := Channel{ID: "offline", Login: "offline", Enabled: true}
	disabledLive := Channel{ID: "disabled", Login: "disabled", Enabled: false}

	tests := []struct {
		name      string
		settings  Settings
		channels  []Channel
		statuses  map[string]ChannelStatus
		recentMap map[string]time.Time
		want      time.Duration
	}{
		{
			name:     "idle uses configured poll",
			settings: Settings{PollSeconds: 300},
			channels: []Channel{offlineChannel},
			want:     300 * time.Second,
		},
		{
			name:     "live fast lane",
			settings: Settings{PollSeconds: 300},
			channels: []Channel{liveChannel},
			statuses: map[string]ChannelStatus{"live": {Live: true}},
			want:     30 * time.Second,
		},
		{
			name:     "recent ended lane",
			settings: Settings{PollSeconds: 300},
			channels: []Channel{recentChannel},
			recentMap: map[string]time.Time{
				"recent": now.Add(-2 * time.Minute),
			},
			want: 45 * time.Second,
		},
		{
			name:     "recent started lane",
			settings: Settings{PollSeconds: 300},
			channels: []Channel{recentChannel},
			statuses: map[string]ChannelStatus{
				"recent": {LastStartedAt: now.Add(-2 * time.Minute).Format(time.RFC3339)},
			},
			want: 45 * time.Second,
		},
		{
			name:     "old recent falls back to normal",
			settings: Settings{PollSeconds: 300},
			channels: []Channel{recentChannel},
			recentMap: map[string]time.Time{
				"recent": now.Add(-10 * time.Minute),
			},
			want: 300 * time.Second,
		},
		{
			name:     "disabled live is ignored",
			settings: Settings{PollSeconds: 300},
			channels: []Channel{disabledLive},
			statuses: map[string]ChannelStatus{"disabled": {Live: true}},
			want:     300 * time.Second,
		},
		{
			name:     "live fast lane respects shorter configured poll",
			settings: Settings{PollSeconds: 30},
			channels: []Channel{liveChannel},
			statuses: map[string]ChannelStatus{"live": {Live: true}},
			want:     30 * time.Second,
		},
		{
			name:     "recent lane respects shorter configured poll",
			settings: Settings{PollSeconds: 30},
			channels: []Channel{recentChannel},
			recentMap: map[string]time.Time{
				"recent": now.Add(-time.Minute),
			},
			want: 30 * time.Second,
		},
		{
			name:     "invalid poll normalizes to minimum",
			settings: Settings{PollSeconds: 5},
			channels: []Channel{offlineChannel},
			want:     30 * time.Second,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := choosePollInterval(test.settings, test.channels, test.statuses, test.recentMap, now)
			if got != test.want {
				t.Fatalf("choosePollInterval = %v, want %v", got, test.want)
			}
		})
	}
}

func TestDueChannelLoginsStaggerAndFastLane(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	normal := 300 * time.Second
	idle := Channel{ID: "idle-channel", Login: "idle", Enabled: true}
	live := Channel{ID: "live-channel", Login: "live", Enabled: true}
	recent := Channel{ID: "recent-channel", Login: "recent", Enabled: true}
	disabled := Channel{ID: "disabled-channel", Login: "disabled", Enabled: false}
	channels := []Channel{idle, live, recent, disabled}

	idleJitter := channelPollJitter(idle, normal)
	if idleJitter <= 0 {
		t.Fatalf("expected non-zero jitter for %q", idle.ID)
	}
	statuses := map[string]ChannelStatus{
		idle.ID:     {LastChecked: now.Add(-normal - idleJitter + time.Second).Format(time.RFC3339)},
		live.ID:     {Live: true, LastChecked: now.Add(-30 * time.Second).Format(time.RFC3339)},
		recent.ID:   {LastChecked: now.Add(-44 * time.Second).Format(time.RFC3339)},
		disabled.ID: {LastChecked: now.Add(-time.Hour).Format(time.RFC3339)},
	}
	recentMap := map[string]time.Time{recent.ID: now.Add(-2 * time.Minute)}

	got := dueChannelLogins(channels, statuses, recentMap, now, normal)
	if len(got) != 1 || got[0] != live.Login {
		t.Fatalf("due logins before idle jitter = %v, want [%s]", got, live.Login)
	}

	statuses[idle.ID] = ChannelStatus{LastChecked: now.Add(-normal - idleJitter).Format(time.RFC3339)}
	statuses[recent.ID] = ChannelStatus{LastChecked: now.Add(-45 * time.Second).Format(time.RFC3339)}
	got = dueChannelLogins(channels, statuses, recentMap, now, normal)
	if len(got) != 3 {
		t.Fatalf("due logins at due time = %v, want idle, live, recent", got)
	}
	if got[0] != idle.Login || got[1] != live.Login || got[2] != recent.Login {
		t.Fatalf("due login order = %v", got)
	}

	statuses[live.ID] = ChannelStatus{LastChecked: now.Add(-29 * time.Second).Format(time.RFC3339)}
	statuses[recent.ID] = ChannelStatus{LastChecked: now.Add(-44 * time.Second).Format(time.RFC3339)}
	statuses[idle.ID] = ChannelStatus{LastChecked: now.Add(-time.Second).Format(time.RFC3339)}
	if got := dueChannelLogins(channels, statuses, recentMap, now, normal); len(got) != 0 {
		t.Fatalf("due logins too early = %v", got)
	}

	statuses[live.ID] = ChannelStatus{LastChecked: now.Add(-time.Hour).Format(time.RFC3339)}
	if got := dueChannelLogins([]Channel{live}, map[string]ChannelStatus{live.ID: {Live: true}}, nil, now, normal); len(got) != 1 || got[0] != live.Login {
		t.Fatalf("live channel should always become due = %v", got)
	}
}

func TestNextChannelDueDelay(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	normal := 120 * time.Second
	channel := Channel{ID: "one", Login: "one", Enabled: true}
	jitter := channelPollJitter(channel, normal)

	statuses := map[string]ChannelStatus{
		channel.ID: {LastChecked: now.Add(-normal + 10*time.Second - jitter).Format(time.RFC3339)},
	}
	delay, ok := nextChannelDueDelay([]Channel{channel}, statuses, nil, now, normal)
	if !ok || delay != 10*time.Second {
		t.Fatalf("nextChannelDueDelay = %v, %v; want 10s, true", delay, ok)
	}

	if delay, ok := nextChannelDueDelay([]Channel{{ID: "off", Login: "off", Enabled: false}}, nil, nil, now, normal); ok || delay != 0 {
		t.Fatalf("no enabled channels = %v, %v", delay, ok)
	}

	delay, ok = nextChannelDueDelay([]Channel{channel}, map[string]ChannelStatus{}, nil, now, normal)
	if !ok || delay != 0 {
		t.Fatalf("never checked channel delay = %v, %v; want 0, true", delay, ok)
	}
}

func TestWakeCatchUpHelpers(t *testing.T) {
	if wakeCatchUpNeeded(61*time.Second, 30*time.Second) != true {
		t.Fatal("expected wake catch-up past 2x interval")
	}
	if wakeCatchUpNeeded(60*time.Second, 30*time.Second) {
		t.Fatal("exactly 2x interval should not count as wake")
	}
	if wakeCatchUpNeeded(0, 30*time.Second) || wakeCatchUpNeeded(5*time.Second, 0) {
		t.Fatal("zero elapsed or expected should not count as wake")
	}
	start := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	if got := wallElapsed(start, start.Add(90*time.Second)); got != 90*time.Second {
		t.Fatalf("wallElapsed = %v", got)
	}
}

func TestMonitorWakeCatchUpRecordedInHealth(t *testing.T) {
	app := newTestApp(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	app.mu.Lock()
	app.startedAt = now.Add(-time.Hour)
	app.lastCheck = now.Add(-5 * time.Minute)
	app.mu.Unlock()

	if !app.monitorStartupCatchUp(now) {
		t.Fatal("expected startup catch-up after long gap")
	}
	health := app.Health()
	if health.LastWakeAt != now.UTC().Format(time.RFC3339) {
		t.Fatalf("LastWakeAt = %q", health.LastWakeAt)
	}

	app.mu.Lock()
	app.lastCheck = now.Add(-time.Second)
	app.lastWake = time.Time{}
	app.mu.Unlock()
	if app.monitorStartupCatchUp(now) {
		t.Fatal("fresh last check should not trigger wake")
	}
	if !app.checkWakeCatchUp(now, 3*time.Minute, time.Minute) {
		t.Fatal("expected elapsed timer to trigger wake")
	}
	if got := app.Health().LastWakeAt; got != now.UTC().Format(time.RFC3339) {
		t.Fatalf("LastWakeAt after timer wake = %q", got)
	}
	if app.checkWakeCatchUp(now, 90*time.Second, time.Minute) {
		t.Fatal("elapsed under 2x should not trigger wake")
	}
}

func TestHealthUsesFastestActiveInterval(t *testing.T) {
	app := newTestApp(t)
	now := time.Now()
	app.mu.Lock()
	app.cfg.Settings.PollSeconds = 300
	app.cfg.Channels = []Channel{{ID: "live", Login: "live", Enabled: true}}
	app.statuses = map[string]ChannelStatus{"live": {Live: true, LastChecked: now.Add(-time.Minute).Format(time.RFC3339)}}
	app.startedAt = now.Add(-time.Hour)
	app.lastCheck = now.Add(-7 * time.Minute)
	app.mu.Unlock()

	if health := app.Health(); health.Status != healthStatusUnhealthy {
		t.Fatalf("live fast lane health = %+v, want unhealthy", health)
	}

	app.mu.Lock()
	app.statuses["live"] = ChannelStatus{LastChecked: now.Add(-time.Minute).Format(time.RFC3339)}
	app.mu.Unlock()
	if health := app.Health(); health.Status != healthStatusHealthy {
		t.Fatalf("idle health = %+v, want healthy", health)
	}
}
