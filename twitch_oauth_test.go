package main

import "testing"

func TestTwitchOAuthClientID(t *testing.T) {
	t.Setenv(twitchOAuthClientIDEnv, "client-123")
	if got := twitchOAuthClientID(); got != "client-123" {
		t.Fatalf("client id = %q", got)
	}
	if got := twitchAPIErrorMessage([]byte(`{"message":"nope"}`), "fallback"); got != "nope" {
		t.Fatalf("message = %q", got)
	}
}
