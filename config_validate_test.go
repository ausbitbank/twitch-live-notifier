package main

import "testing"

func TestNormalizeLoginAndWebhookURL(t *testing.T) {
	login, err := normalizeTwitchLogin(" https://www.twitch.tv/TestStreamer ")
	if err != nil || login != "teststreamer" {
		t.Fatalf("login = %q, %v", login, err)
	}
	if _, err := normalizeTwitchLogin("not a login!"); err == nil {
		t.Fatal("invalid login was accepted")
	}
	url, err := normalizeWebhookURL("https://discord.com/api/webhooks/1234567890/abcdefghij")
	if err != nil || url == "" {
		t.Fatalf("webhook url = %q, %v", url, err)
	}
	if _, err := normalizeWebhookURL("http://example.com/hook"); err == nil {
		t.Fatal("non-https webhook was accepted")
	}
}
