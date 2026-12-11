package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsRoutePartialUpdate(t *testing.T) {
	app := newTestApp(t)
	mux := http.NewServeMux()
	registerSettingsRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()

	response, err := http.Post(server.URL+"/api/settings", "application/json", strings.NewReader(`{"paused":true}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST settings status = %d", response.StatusCode)
	}

	request, _ := http.NewRequest(http.MethodPut, server.URL+"/api/settings", strings.NewReader(`{"paused":true}`))
	request.Header.Set("Content-Type", "application/json")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PUT settings status = %d", response.StatusCode)
	}
	settings := app.ConfigSnapshot().Settings
	if !settings.Paused || settings.PollSeconds != 120 {
		t.Fatalf("settings = %+v", settings)
	}
}
