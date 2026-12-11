package main

import "testing"

func TestAddUpdateRemoveWebhookInput(t *testing.T) {
	app := newTestApp(t)
	webhook, err := app.AddWebhookInput(WebhookInput{Label: "Community", URL: "https://discord.com/api/webhooks/1234567890/abcdefghij", Enabled: true, Template: defaultTemplate()})
	if err != nil {
		t.Fatalf("AddWebhookInput: %v", err)
	}
	updated, err := app.UpdateWebhookInput(webhook.ID, WebhookInput{Label: "Renamed", URL: webhook.URL, Enabled: false, Template: defaultTemplate()})
	if err != nil || updated.Label != "Renamed" || updated.Enabled {
		t.Fatalf("UpdateWebhookInput = %+v, %v", updated, err)
	}
	if err := app.RemoveWebhook(webhook.ID); err != nil {
		t.Fatalf("RemoveWebhook: %v", err)
	}
}

func TestRemoveChannelAndSetEnabled(t *testing.T) {
	app := newTestApp(t)
	app.mu.Lock()
	app.cfg.Channels = []Channel{{ID: "c1", Login: "alpha", DisplayName: "Alpha", Enabled: true}}
	app.statuses["c1"] = ChannelStatus{Live: true}
	app.mu.Unlock()
	if err := app.SetChannelEnabled("c1", false); err != nil {
		t.Fatalf("SetChannelEnabled: %v", err)
	}
	if app.ConfigSnapshot().Channels[0].Enabled {
		t.Fatal("channel was not disabled")
	}
	if err := app.RemoveChannel("c1"); err != nil {
		t.Fatalf("RemoveChannel: %v", err)
	}
	if len(app.ConfigSnapshot().Channels) != 0 {
		t.Fatal("channel was not removed")
	}
	if _, ok := app.DashboardState().Statuses["c1"]; ok {
		t.Fatal("status was not removed with the channel")
	}
}
