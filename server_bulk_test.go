package main

import "testing"

func TestBulkChannelActionEnableAndDelete(t *testing.T) {
	app := newTestApp(t)
	app.mu.Lock()
	app.cfg.Channels = []Channel{{ID: "c1", Login: "alpha", DisplayName: "Alpha", Enabled: false}}
	app.mu.Unlock()
	response, err := app.BulkChannelAction("enable", []string{"c1"}, nil)
	if err != nil || response.Updated != 1 {
		t.Fatalf("enable = %+v, %v", response, err)
	}
	if !app.ConfigSnapshot().Channels[0].Enabled {
		t.Fatal("channel was not enabled")
	}
	if _, err := app.BulkChannelAction("delete", []string{"c1"}, nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(app.ConfigSnapshot().Channels) != 0 {
		t.Fatal("channel was not deleted")
	}
}
