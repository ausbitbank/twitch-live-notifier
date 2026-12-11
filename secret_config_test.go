package main

import "testing"

func TestMarkSecretUnavailable(t *testing.T) {
	cfg := Config{Webhooks: []Webhook{{ID: "w", URLSecretID: "url-w"}}}
	markSecretUnavailable(&cfg)
	if !cfg.Webhooks[0].Invalid || cfg.Webhooks[0].LastError == "" {
		t.Fatalf("webhook = %+v", cfg.Webhooks[0])
	}
}
