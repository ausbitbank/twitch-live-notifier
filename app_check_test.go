package main

import "testing"

func TestDeliveryRecordForAndCleanupVerb(t *testing.T) {
	record := deliveryRecordFor(Channel{ID: "c", Login: "alpha", DisplayName: "Alpha"}, Webhook{ID: "w", Label: "Community"}, StreamInfo{StreamID: "s", Title: "T", Game: "G"})
	if record.ChannelID != "c" || record.WebhookLabel != "Community" || record.StreamID != "s" {
		t.Fatalf("record = %+v", record)
	}
	if cleanupVerb(cleanupDelete) != "delete" || cleanupVerb(cleanupEdit) != "update" || cleanupVerb(cleanupPost) != "post the ended message for" {
		t.Fatal("cleanup verbs changed")
	}
}
