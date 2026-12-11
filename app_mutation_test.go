package main

import "testing"

func TestMutationHelpers(t *testing.T) {
	cfg := &Config{Channels: []Channel{{ID: "c1", Login: "alpha"}}, Webhooks: []Webhook{{ID: "w1"}}}
	if channelIndexIn(cfg, "c1") != 0 || channelByLoginIn(cfg, "ALPHA") == nil {
		t.Fatal("channel lookups failed")
	}
	if webhookIndexIn(cfg, "w1") != 0 || findWebhook(cfg.Webhooks, "w1") == nil {
		t.Fatal("webhook lookups failed")
	}
	app := newTestApp(t)
	for i := 0; i < maxActivityEntries+5; i++ {
		app.addActivity(deliveryLevelInfo, "entry")
	}
	if len(app.StateSnapshot().Activity) != maxActivityEntries {
		t.Fatalf("activity length = %d", len(app.StateSnapshot().Activity))
	}
}
