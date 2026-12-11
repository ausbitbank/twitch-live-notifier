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
