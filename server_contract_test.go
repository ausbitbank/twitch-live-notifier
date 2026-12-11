package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newContractServer(t *testing.T) (*App, *httptest.Server) {
	t.Helper()
	app := newTestApp(t)
	handler := withSecurity(withDashboardAuth(app, withLocalJSONGuard(newDashboardHandler(app, func() {}))))
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return app, server
}

func TestDashboardStateContract(t *testing.T) {
	_, server := newContractServer(t)
	response, err := http.Get(server.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	var body struct {
		Version  string                   `json:"version"`
		Config   Config                   `json:"config"`
		Statuses map[string]ChannelStatus `json:"statuses"`
		Activity []Activity               `json:"activity"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if body.Version == "" || body.Config.Settings.Theme == "" || body.Statuses == nil {
		t.Fatalf("incomplete state: %+v", body)
	}
}

func TestSettingsContract(t *testing.T) {
	app, server := newContractServer(t)
	payload := []byte(`{"poll_seconds":300,"theme":"light","paused":true}`)
	request, err := http.NewRequest(http.MethodPut, server.URL+"/api/settings", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	state := app.DashboardState()
	if state.Config.Settings.PollSeconds != 300 || state.Config.Settings.Theme != "light" || !state.Config.Settings.Paused {
		t.Fatalf("settings not applied: %+v", state.Config.Settings)
	}
}

func TestMutatingRoutesRequireJSONAndSameOrigin(t *testing.T) {
	_, server := newContractServer(t)

	request, err := http.NewRequest(http.MethodPost, server.URL+"/api/channels", bytes.NewReader([]byte(`{"login":"x"}`)))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("missing JSON content type = %d, want 415", response.StatusCode)
	}

	request, err = http.NewRequest(http.MethodPost, server.URL+"/api/channels", bytes.NewReader([]byte(`{"login":"x"}`)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://example.com")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin request = %d, want 403", response.StatusCode)
	}
}
