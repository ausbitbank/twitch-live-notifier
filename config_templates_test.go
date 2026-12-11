package main

import "testing"

func TestTemplateDefaultsAndCleanup(t *testing.T) {
	live := defaultTemplate()
	ended := defaultEndedTemplate()
	if live.Color == ended.Color || live.PingStreamer == nil || *live.PingStreamer != true {
		t.Fatalf("live defaults = %+v", live)
	}
	if ended.PingStreamer == nil || *ended.PingStreamer {
		t.Fatalf("ended defaults = %+v", ended)
	}
	cleanup := normalizeCleanupSettings(CleanupSettings{Mode: cleanupEdit})
	if cleanup.Mode != cleanupEdit || cleanup.Template == nil {
		t.Fatalf("cleanup = %+v", cleanup)
	}
	if off := normalizeCleanupSettings(CleanupSettings{Mode: cleanupAliasOff}); off.Mode != cleanupOff || off.Template != nil {
		t.Fatalf("legacy cleanup = %+v", off)
	}
}
