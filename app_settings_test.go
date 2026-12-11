package main

import "testing"

func TestUpdateSettingsAndPause(t *testing.T) {
	app := newTestApp(t)
	if err := app.UpdateSettings(Settings{PollSeconds: 5, Theme: "neon"}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	settings := app.ConfigSnapshot().Settings
	if settings.PollSeconds != 30 || settings.Theme != themeDark {
		t.Fatalf("settings = %+v", settings)
	}
	if app.IsPaused() {
		t.Fatal("app started paused")
	}
	if _, err := app.TogglePause(); err != nil {
		t.Fatalf("TogglePause: %v", err)
	}
	if !app.IsPaused() {
		t.Fatal("TogglePause did not pause")
	}
	if app.pollInterval().Seconds() != 30 {
		t.Fatalf("poll interval = %v", app.pollInterval())
	}
}
