package main

import (
	"strings"
	"testing"
	"time"
)

func TestBuildTestWebhookPayload(t *testing.T) {
	payload := buildTestWebhookPayload(time.Now())
	if !strings.Contains(payload.Content, appName) || len(payload.Embeds) != 1 {
		t.Fatalf("test payload = %+v", payload)
	}
	mentions := allowedMentionsFor(Webhook{Template: defaultTemplate()}, StreamInfo{DiscordID: "123456789012345678"})
	if mentions == nil || len(mentions.Users) != 1 {
		t.Fatalf("allowed mentions = %+v", mentions)
	}
}
