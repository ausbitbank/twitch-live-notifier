package main

import (
	"strings"
	"testing"
)

func TestConfigExportFilenameAndRedaction(t *testing.T) {
	if !strings.Contains(configExportFilename(false), "redacted") || !strings.Contains(configExportFilename(true), "with-secrets") {
		t.Fatal("export filename suffix is wrong")
	}
	app := newTestApp(t)
	injectWebhook(t, app, "Community", "https://discord.com/api/webhooks/1234567890/abcdefghij")
	exported := app.ExportConfig(false)
	if len(exported.Webhooks) != 1 || exported.Webhooks[0].URL != "" || !exported.Webhooks[0].URLRedacted {
		t.Fatalf("redacted export = %+v", exported.Webhooks)
	}
}
