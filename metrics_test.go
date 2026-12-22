package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsPrometheusOutputAndPrivacy(t *testing.T) {
	app := newTestApp(t)
	webhook := injectWebhook(t, app, "Private Label", "https://discord.com/api/webhooks/123456789012345678/supersecrettoken")
	if err := app.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
		cfg.Channels = append(cfg.Channels,
			Channel{
				ID:           "live-channel",
				Login:        "secretlogin",
				DisplayName:  "Secret Streamer",
				Enabled:      true,
				Destinations: []Destination{{WebhookID: webhook.ID}},
			},
			Channel{
				ID:          "paused-channel",
				Login:       "pausedlogin",
				DisplayName: "Paused Streamer",
				Enabled:     false,
			},
		)
		return true, nil
	}); err != nil {
		t.Fatalf("mutateState: %v", err)
	}
	checkTime := time.Unix(1700000000, 0).UTC()
	app.mu.Lock()
	app.statuses["live-channel"] = ChannelStatus{
		Live:  true,
		Title: "Secret Stream Title",
		Game:  "Secret Game",
	}
	app.checking = true
	app.lastCheck = checkTime
	app.lastCheckSummary = CheckSummary{Channels: 2, Live: 1, Posted: 1, Errors: 0}
	app.mu.Unlock()
	app.recordDelivery(DeliveryRecord{
		ID:         newID(),
		Time:       checkTime.Format(time.RFC3339),
		Kind:       deliveryKindPosted,
		Level:      deliveryLevelSuccess,
		ChannelID:  "live-channel",
		Title:      "Secret Stream Title",
		MessageURL: "https://discord.com/channels/1/2/3",
	})

	body := app.prometheusMetrics()
	expected := []string{
		"tld_up 1",
		`tld_version_info{version="` + Version + `"} 1`,
		`tld_channels{enabled="true"} 1`,
		`tld_channels{enabled="false"} 1`,
		"tld_destinations 1",
		"tld_live_streams 1",
		"tld_checking 1",
		"tld_last_check_timestamp_seconds 1700000000",
		`tld_check_summary{result="channels"} 2`,
		`tld_check_summary{result="live"} 1`,
		`tld_check_summary{result="posted"} 1`,
		`tld_check_summary{result="errors"} 0`,
		`tld_delivery_total{kind="posted",level="success"} 1`,
		"tld_backup_snapshots_total ",
		"tld_undo_available 0",
	}
	for _, line := range expected {
		if !strings.Contains(body, line) {
			t.Errorf("metrics missing %q\n%s", line, body)
		}
	}
	forbidden := []string{
		"discord.com",
		"supersecrettoken",
		"secretlogin",
		"pausedlogin",
		"Secret Stream Title",
		"Secret Streamer",
		"Private Label",
		"https://",
	}
	for _, value := range forbidden {
		if strings.Contains(body, value) {
			t.Errorf("metrics leaked %q\n%s", value, body)
		}
	}
}

func TestMetricsEndpointAuthAndContentType(t *testing.T) {
	app := newTestApp(t)
	const token = "test-dashboard-token-123"
	if err := app.SetDashboardToken(token); err != nil {
		t.Fatalf("SetDashboardToken: %v", err)
	}
	handler := withDashboardAuth(app, newDashboardHandler(app, func() {}))

	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/metrics", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized metrics status = %d, want 401", unauthorized.Code)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/metrics", nil)
	request.Header.Set("X-Dashboard-Token", token)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("metrics status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "text/plain; version=0.0.4") {
		t.Fatalf("metrics content type = %q", contentType)
	}
	if !strings.Contains(recorder.Body.String(), "tld_up 1\n") {
		t.Fatalf("metrics body missing tld_up: %s", recorder.Body.String())
	}
}
