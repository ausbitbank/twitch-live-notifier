package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpsAlertsFailureCooldownAndRecovery(t *testing.T) {
	app := newTestApp(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	var posted []string
	var heartbeats []string
	app.opsPost = func(_ context.Context, targetURL, content string) error {
		mu.Lock()
		defer mu.Unlock()
		posted = append(posted, targetURL+"|"+content)
		return nil
	}
	app.opsHeartbeat = func(_ context.Context, targetURL string) error {
		mu.Lock()
		defer mu.Unlock()
		heartbeats = append(heartbeats, targetURL)
		return nil
	}
	app.mu.Lock()
	app.cfg.Settings.PollSeconds = 120
	app.cfg.Settings.OpsAlerts = &OpsAlerts{
		WebhookURL:       "https://ops.example/webhook",
		CooldownMinutes:  30,
		FailureThreshold: 2,
		HeartbeatURL:     "https://ops.example/heartbeat",
	}
	app.startedAt = now
	app.lastCheck = now
	app.mu.Unlock()

	failureSummary := CheckSummary{Errors: 1}
	failureErr := errors.New("Twitch timed out")
	app.recordCheckResult(failureSummary, failureErr)
	app.afterCheckOps(context.Background(), failureSummary, failureErr, now)
	if got := len(posted); got != 0 {
		t.Fatalf("posted before threshold: %v", posted)
	}
	if health := app.Health(); health.ConsecutiveCheckFailures != 1 || health.OpsAlertActive {
		t.Fatalf("health after first failure = %+v", health)
	}

	firstAlertAt := now.Add(time.Minute)
	app.recordCheckResult(failureSummary, failureErr)
	app.afterCheckOps(context.Background(), failureSummary, failureErr, firstAlertAt)
	if len(posted) != 1 {
		t.Fatalf("posted = %v, want one alert", posted)
	}
	if !strings.HasPrefix(posted[0], "https://ops.example/webhook|⚠️ Twitch Live to Discord ops alert:") {
		t.Fatalf("alert = %q", posted[0])
	}
	if !strings.Contains(posted[0], "2 consecutive check failures: Twitch timed out") {
		t.Fatalf("alert missing failure detail: %q", posted[0])
	}
	if len(heartbeats) != 0 {
		t.Fatalf("heartbeat sent during failure: %v", heartbeats)
	}
	if health := app.Health(); !health.OpsAlertActive || health.ConsecutiveCheckFailures != 2 {
		t.Fatalf("health after alert = %+v", health)
	}

	app.mu.Lock()
	app.lastCheck = firstAlertAt.Add(10 * time.Minute)
	app.mu.Unlock()
	app.evaluateOpsAlerts(context.Background(), firstAlertAt.Add(10*time.Minute))
	if len(posted) != 1 {
		t.Fatalf("alert repeated during cooldown: %v", posted)
	}
	app.mu.Lock()
	app.lastCheck = firstAlertAt.Add(30 * time.Minute)
	app.mu.Unlock()
	app.evaluateOpsAlerts(context.Background(), firstAlertAt.Add(30*time.Minute))
	if len(posted) != 2 {
		t.Fatalf("alert not repeated after cooldown: %v", posted)
	}

	recoveredAt := firstAlertAt.Add(31 * time.Minute)
	app.recordCheckResult(CheckSummary{}, nil)
	app.mu.Lock()
	app.lastCheck = recoveredAt
	app.mu.Unlock()
	app.afterCheckOps(context.Background(), CheckSummary{}, nil, recoveredAt)
	if len(posted) != 3 {
		t.Fatalf("posted = %v, want recovery message", posted)
	}
	recovery := posted[2]
	if !strings.HasPrefix(recovery, "https://ops.example/webhook|✅") || !strings.Contains(recovery, "recovered") {
		t.Fatalf("recovery = %q", recovery)
	}
	if health := app.Health(); health.OpsAlertActive || health.ConsecutiveCheckFailures != 0 {
		t.Fatalf("health after recovery = %+v", health)
	}
	if len(heartbeats) != 1 || heartbeats[0] != "https://ops.example/heartbeat" {
		t.Fatalf("heartbeats after recovery = %v", heartbeats)
	}

	app.maybeSendOpsHeartbeat(context.Background(), recoveredAt.Add(60*time.Second))
	if len(heartbeats) != 1 {
		t.Fatalf("heartbeat sent too soon: %v", heartbeats)
	}
	app.maybeSendOpsHeartbeat(context.Background(), recoveredAt.Add(121*time.Second))
	if len(heartbeats) != 2 {
		t.Fatalf("heartbeat not sent after poll interval: %v", heartbeats)
	}
}

func TestOpsAlertsStalePausedAndInvalid(t *testing.T) {
	app := newTestApp(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var posted []string
	app.opsPost = func(_ context.Context, _ string, content string) error {
		mu.Lock()
		defer mu.Unlock()
		posted = append(posted, content)
		return nil
	}
	app.mu.Lock()
	app.cfg.Settings.PollSeconds = 120
	app.cfg.Settings.OpsAlerts = &OpsAlerts{
		WebhookURL:       "https://ops.example/webhook",
		FailureThreshold: 3,
		NotifyInvalid:    true,
	}
	app.cfg.Webhooks = []Webhook{{ID: "bad-webhook", Label: "Bad webhook", Enabled: true, Invalid: true, LastError: "403 Forbidden"}}
	app.startedAt = now.Add(-time.Hour)
	app.lastCheck = now.Add(-10 * time.Minute)
	app.mu.Unlock()

	app.evaluateOpsAlerts(context.Background(), now)
	if len(posted) != 2 {
		t.Fatalf("posted = %v, want stale and invalid alerts", posted)
	}
	joined := strings.Join(posted, "\n")
	if !strings.Contains(joined, "no check has completed for") {
		t.Fatalf("missing stale alert: %q", joined)
	}
	if !strings.Contains(joined, `destination "Bad webhook" is invalid: 403 Forbidden`) {
		t.Fatalf("missing invalid alert: %q", joined)
	}
	if !app.Health().OpsAlertActive {
		t.Fatal("health should report active ops alert")
	}

	app.mu.Lock()
	app.cfg.Settings.Paused = true
	app.mu.Unlock()
	app.evaluateOpsAlerts(context.Background(), now.Add(time.Minute))
	if len(posted) != 2 {
		t.Fatalf("paused app sent alerts: %v", posted)
	}
	if app.Health().OpsAlertActive {
		t.Fatal("paused app should clear active ops alert")
	}

	app.mu.Lock()
	app.cfg.Settings.Paused = false
	app.cfg.Webhooks[0].Invalid = false
	app.lastCheck = now.Add(2 * time.Minute)
	app.mu.Unlock()
	app.evaluateOpsAlerts(context.Background(), now.Add(2*time.Minute))
	if len(posted) != 2 {
		t.Fatalf("cleared conditions should not send after paused clear: %v", posted)
	}
}

func TestOpsAlertsInvalidConditionRecoveryAndDisabled(t *testing.T) {
	app := newTestApp(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var posted []string
	app.opsPost = func(_ context.Context, _ string, content string) error {
		posted = append(posted, content)
		return nil
	}
	app.mu.Lock()
	app.cfg.Settings.PollSeconds = 120
	app.cfg.Settings.OpsAlerts = &OpsAlerts{
		WebhookURL:       "https://ops.example/webhook",
		FailureThreshold: 3,
		NotifyInvalid:    true,
	}
	app.cfg.Webhooks = []Webhook{{ID: "bad", Label: "Bad", Enabled: true, Invalid: true}}
	app.startedAt = now
	app.lastCheck = now
	app.mu.Unlock()

	app.evaluateOpsAlerts(context.Background(), now)
	if len(posted) != 1 || !strings.Contains(posted[0], `destination "Bad" is invalid`) {
		t.Fatalf("invalid alert = %v", posted)
	}
	app.mu.Lock()
	app.cfg.Webhooks[0].Invalid = false
	app.mu.Unlock()
	app.evaluateOpsAlerts(context.Background(), now.Add(time.Minute))
	if len(posted) != 2 || !strings.Contains(posted[1], "recovered") {
		t.Fatalf("invalid recovery = %v", posted)
	}

	posted = nil
	app.mu.Lock()
	app.cfg.Settings.OpsAlerts.NotifyInvalid = false
	app.cfg.Webhooks[0].Invalid = true
	app.mu.Unlock()
	app.evaluateOpsAlerts(context.Background(), now.Add(2*time.Minute))
	if len(posted) != 0 {
		t.Fatalf("invalid destination alerted with NotifyInvalid off: %v", posted)
	}
}

func TestOpsAlertsHTTPPostAndHeartbeat(t *testing.T) {
	app := newTestApp(t)
	var mu sync.Mutex
	var methods []string
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		methods = append(methods, r.Method+" "+r.URL.Path)
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	app.mu.Lock()
	app.cfg.Settings.PollSeconds = 120
	app.cfg.Settings.OpsAlerts = &OpsAlerts{
		WebhookURL:       server.URL + "/ops",
		HeartbeatURL:     server.URL + "/heartbeat",
		FailureThreshold: 1,
	}
	app.startedAt = now
	app.lastCheck = now
	app.mu.Unlock()

	app.recordCheckResult(CheckSummary{Errors: 1}, errors.New("boom"))
	app.afterCheckOps(context.Background(), CheckSummary{Errors: 1}, errors.New("boom"), now)
	mu.Lock()
	if len(methods) != 1 || methods[0] != "POST /ops" {
		t.Fatalf("methods after alert = %v", methods)
	}
	var payload struct {
		Content         string `json:"content"`
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &payload); err != nil {
		t.Fatalf("decode ops payload: %v", err)
	}
	if !strings.Contains(payload.Content, "⚠️ Twitch Live to Discord ops alert: 1 consecutive check failures: boom") {
		t.Fatalf("content = %q", payload.Content)
	}
	if payload.AllowedMentions.Parse == nil || len(payload.AllowedMentions.Parse) != 0 {
		t.Fatalf("allowed_mentions = %+v", payload.AllowedMentions)
	}
	mu.Unlock()

	app.recordCheckResult(CheckSummary{}, nil)
	app.afterCheckOps(context.Background(), CheckSummary{}, nil, now.Add(time.Minute))
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 3 {
		t.Fatalf("methods after recovery = %v", methods)
	}
	foundHeartbeat := false
	for _, method := range methods {
		if method == "GET /heartbeat" {
			foundHeartbeat = true
		}
	}
	if !foundHeartbeat {
		t.Fatalf("heartbeat GET missing: %v", methods)
	}
}

func TestUpdateSettingsOpsAlertFields(t *testing.T) {
	app := newTestApp(t)
	app.mu.Lock()
	app.cfg.Settings.DashboardTokenHash = "preserved-hash"
	app.mu.Unlock()

	body := `{"language":"de","catch_up_missed":"post","ops_alerts":{"webhook_url":"https://discord.com/api/webhooks/123/abc","cooldown_minutes":0,"failure_threshold":99},"trusted_proxies":["10.0.0.1","10.0.0.1","bad"]}`
	request, _ := http.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")

	mux := http.NewServeMux()
	registerSettingsRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()
	request.URL.Scheme = "http"
	request.URL.Host = strings.TrimPrefix(server.URL, "http://")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PUT settings status = %d", response.StatusCode)
	}

	settings := app.ConfigSnapshot().Settings
	if settings.Language != "de" || settings.CatchUpMissed != "post" {
		t.Fatalf("settings = %+v", settings)
	}
	if settings.OpsAlerts == nil {
		t.Fatal("ops alerts missing")
	}
	if settings.OpsAlerts.WebhookURL != "https://discord.com/api/webhooks/123/abc" {
		t.Fatalf("ops webhook = %q", settings.OpsAlerts.WebhookURL)
	}
	if settings.OpsAlerts.CooldownMinutes != 30 || settings.OpsAlerts.FailureThreshold != 20 {
		t.Fatalf("ops alerts normalized = %+v", settings.OpsAlerts)
	}
	if len(settings.TrustedProxies) != 1 || settings.TrustedProxies[0] != "10.0.0.1/32" {
		t.Fatalf("trusted proxies = %v", settings.TrustedProxies)
	}
	if settings.DashboardTokenHash != "preserved-hash" {
		t.Fatalf("dashboard token hash = %q", settings.DashboardTokenHash)
	}

	clearBody := `{"ops_alerts":null}`
	clearRequest, _ := http.NewRequest(http.MethodPut, server.URL+"/api/settings", strings.NewReader(clearBody))
	clearRequest.Header.Set("Content-Type", "application/json")
	clearResponse, err := http.DefaultClient.Do(clearRequest)
	if err != nil {
		t.Fatal(err)
	}
	clearResponse.Body.Close()
	if clearResponse.StatusCode != http.StatusOK {
		t.Fatalf("clear ops alerts status = %d", clearResponse.StatusCode)
	}
	if app.ConfigSnapshot().Settings.OpsAlerts != nil {
		t.Fatalf("ops alerts not cleared: %+v", app.ConfigSnapshot().Settings.OpsAlerts)
	}
}
