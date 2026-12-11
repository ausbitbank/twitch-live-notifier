package main

import (
	"net/http"
	"net/http/httptest"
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
