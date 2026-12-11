package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseDiscordWebhookInfo(t *testing.T) {
	info, err := parseDiscordWebhookInfo([]byte(`{
		"id": "123456789012345678",
		"name": "Live alerts",
		"channel_id": "223456789012345678",
		"guild_id": "323456789012345678",
		"token": "should-not-leak"
	}`))
	if err != nil {
		t.Fatalf("parseDiscordWebhookInfo: %v", err)
	}
	if info.Name != "Live alerts" || info.ChannelID != "223456789012345678" || info.GuildID != "323456789012345678" {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestParseDiscordWebhookInfoRejectsEmpty(t *testing.T) {
	if _, err := parseDiscordWebhookInfo([]byte(`{"id":"1"}`)); err == nil {
		t.Fatal("expected an error for a response without metadata")
	}
	if _, err := parseDiscordWebhookInfo([]byte(`not json`)); err == nil {
		t.Fatal("expected an error for invalid JSON")
	}
}

func TestInspectDiscordWebhook(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"123456789012345678","name":"Live alerts","channel_id":"223456789012345678","guild_id":"323456789012345678"}`))
	}))
	defer server.Close()
	info, err := inspectDiscordWebhook(newDiscordRateLimiter(), context.Background(), server.URL+"/api/webhooks/1/token")
	if err != nil {
		t.Fatalf("inspectDiscordWebhook: %v", err)
	}
	if info.Name != "Live alerts" || info.GuildID != "323456789012345678" {
		t.Fatalf("info = %+v", info)
	}
}
