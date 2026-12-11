package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRegisteredRoutesServeState(t *testing.T) {
	app := newTestApp(t)
	mux := http.NewServeMux()
	registerChannelRoutes(mux, app)
	registerWebhookRoutes(mux, app)
	registerSettingsRoutes(mux, app)
	registerConfigRoutes(mux, app, func() {})
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()
	response, err := http.Get(server.URL + "/api/preview")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed && response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status %d", response.StatusCode)
	}
}

func TestWebhookCreateHonorsEnabledFalse(t *testing.T) {
	app := newTestApp(t)
	mux := http.NewServeMux()
	registerWebhookRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()
	body := `{"label":"Community","url":"https://discord.com/api/webhooks/1234567890/abcdefghij","enabled":false}`
	response, err := http.Post(server.URL+"/api/webhooks", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	webhooks := app.ConfigSnapshot().Webhooks
	if len(webhooks) != 1 || webhooks[0].Enabled {
		t.Fatalf("webhooks = %+v", webhooks)
	}
}
