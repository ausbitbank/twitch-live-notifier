package main

import (
	"testing"
	"time"
)

func TestCancelTwitchImportReportsMissing(t *testing.T) {
	app := newTestApp(t)
	session := &twitchImportSession{ID: "import1", ExpiresAt: time.Now().Add(time.Minute)}
	app.twitchImports[session.ID] = session
	if !app.CancelTwitchImport(session.ID) {
		t.Fatal("existing import was not cancelled")
	}
	if app.CancelTwitchImport(session.ID) {
		t.Fatal("missing import reported as cancelled")
	}
}
