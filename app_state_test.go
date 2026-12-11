package main

import (
	"testing"
	"time"
)

func TestStateSnapshots(t *testing.T) {
	app := newTestApp(t)
	app.mu.Lock()
	app.cfg.Channels = []Channel{{ID: "c1", Login: "alpha", DisplayName: "Alpha", Enabled: true}}
	app.cfg.Settings.DashboardTokenHash = "hash"
	app.statuses["c1"] = ChannelStatus{Live: true, Viewers: 12}
	app.mu.Unlock()

	cfg := app.ConfigSnapshot()
	cfg.Channels[0].DisplayName = "Changed"
	if app.ConfigSnapshot().Channels[0].DisplayName != "Alpha" {
		t.Fatal("ConfigSnapshot did not clone")
	}
	state := app.StateSnapshot()
	if state.Config.Settings.DashboardTokenHash != "" || !state.DashboardTokenSet {
		t.Fatal("state leaked or lost the token marker")
	}
	if state.Statuses["c1"].Viewers != 12 {
		t.Fatalf("status = %+v", state.Statuses["c1"])
	}
}

func TestStatusFromUser(t *testing.T) {
	now := time.Now()
	status := statusFromUser(&twitchUser{
		Stream: &twitchStream{ID: "s1", Title: "Title", ViewersCount: 5, Game: twitchGame{Name: "Game"}},
	}, now)
	if !status.Live || status.Title != "Title" || status.Game != "Game" || status.Viewers != 5 {
		t.Fatalf("status = %+v", status)
	}
}
