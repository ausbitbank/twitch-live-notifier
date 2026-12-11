package main

import (
	"testing"
	"time"
)

func TestDestinationRateLimitWindow(t *testing.T) {
	future := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	if !destinationRateLimited(Destination{RetryUntil: future}, time.Now()) {
		t.Fatal("future retry window was not respected")
	}
	if destinationRateLimited(Destination{RetryUntil: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}, time.Now()) {
		t.Fatal("expired retry window was respected")
	}
	err := &discordHTTPError{StatusCode: 429, RetryAfter: 2 * time.Second}
	if got := rateLimitDelay(err); got != 2*time.Second {
		t.Fatalf("rateLimitDelay = %v", got)
	}
}
