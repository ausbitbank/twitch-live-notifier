package main

import (
	"testing"
	"time"
)

func TestTwitchImportViewLocked(t *testing.T) {
	app := newTestApp(t)
	session := &twitchImportSession{
		ID:        "import1",
		UserCode:  "ABCD",
		Status:    twitchImportPending,
		ExpiresAt: time.Now().Add(time.Minute),
	}
	app.twitchImports[session.ID] = session
	view := app.twitchImportViewLocked(session)
	if view.ID != "import1" || view.Status != twitchImportPending {
		t.Fatalf("view = %+v", view)
	}
}
