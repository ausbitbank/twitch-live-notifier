package main

import "testing"

func TestPreviewRendersSamplePayload(t *testing.T) {
	app := newTestApp(t)
	payload, unknown := app.Preview(defaultTemplate(), "missing-channel", "Community", nil)
	if len(payload.Embeds) != 1 || payload.Content == "" {
		t.Fatalf("preview payload = %+v", payload)
	}
	if len(unknown) != 0 {
		t.Fatalf("default template reported unknown placeholders: %v", unknown)
	}
}
