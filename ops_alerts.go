package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"twitch-live-notifier/internal/formatutil"
)

const (
	opsAlertCooldownDefault = 30 * time.Minute
	opsAlertHTTPTimeout     = 8 * time.Second
	opsAlertStaleFactor     = 3
)

var opsAlertHTTPClient = &http.Client{Timeout: opsAlertHTTPTimeout}

type opsIncident struct {
	active   bool
	lastSent time.Time
	message  string
}

type opsAlertState struct {
	mu            sync.Mutex
	incidents     map[string]opsIncident
	active        bool
	lastHeartbeat time.Time
}

type opsAlertOutbound struct {
	key      string
	content  string
	recovery bool
}

func (a *App) opsAlertsActive() bool {
	a.opsState.mu.Lock()
	defer a.opsState.mu.Unlock()
	return a.opsState.active
}

func (a *App) clearOpsIncidents() {
	a.opsState.mu.Lock()
	a.opsState.incidents = make(map[string]opsIncident)
	a.opsState.active = false
	a.opsState.mu.Unlock()
}

func (a *App) afterCheckOps(ctx context.Context, summary CheckSummary, err error, now time.Time) {
	opsCtx := ctx
	if opsCtx == nil || opsCtx.Err() != nil {
		opsCtx = context.Background()
	}
	if err == nil && summary.Errors == 0 {
		a.maybeSendOpsHeartbeat(opsCtx, now)
	}
	a.evaluateOpsAlerts(opsCtx, now)
}

func (a *App) evaluateOpsAlerts(ctx context.Context, now time.Time) {
	a.mu.RLock()
	paused := a.cfg.Settings.Paused
	settings := a.cfg.Settings
	lastCheck := a.lastCheck
	startedAt := a.startedAt
	consecutiveFailures := a.consecutiveCheckFailures
	lastError := a.lastCheckError
	webhooks := append([]Webhook(nil), a.cfg.Webhooks...)
	a.mu.RUnlock()

	if paused {
		a.clearOpsIncidents()
		return
	}
	ops := normalizeOpsAlerts(settings.OpsAlerts)
	if ops == nil || strings.TrimSpace(ops.WebhookURL) == "" {
		a.clearOpsIncidents()
		return
	}

	conditions := make(map[string]string)
	interval := a.activePollInterval(now)
	baseline := lastCheck
	if baseline.IsZero() {
		baseline = startedAt
	}
	if !baseline.IsZero() && now.Sub(baseline) > time.Duration(opsAlertStaleFactor)*interval {
		conditions["stale_check"] = fmt.Sprintf("no check has completed for %s", formatutil.Duration(now.Sub(baseline)))
	}

	threshold := ops.FailureThreshold
	if threshold <= 0 {
		threshold = 3
	}
	if consecutiveFailures >= threshold {
		message := fmt.Sprintf("%d consecutive check failures", consecutiveFailures)
		if trimmed := strings.TrimSpace(lastError); trimmed != "" {
			message += ": " + truncateText(trimmed, 200)
		}
		conditions["check_failures"] = message
	}

	if ops.NotifyInvalid {
		for _, webhook := range webhooks {
			if !webhook.Invalid {
				continue
			}
			label := strings.TrimSpace(webhook.Label)
			if label == "" {
				label = webhook.ID
			}
			message := fmt.Sprintf("destination %q is invalid", label)
			if trimmed := strings.TrimSpace(webhook.LastError); trimmed != "" {
				message += ": " + truncateText(trimmed, 200)
			}
			conditions["invalid_destination:"+webhook.ID] = message
		}
	}

	cooldown := time.Duration(ops.CooldownMinutes) * time.Minute
	if cooldown <= 0 {
		cooldown = opsAlertCooldownDefault
	}

	var sends []opsAlertOutbound
	a.opsState.mu.Lock()
	if a.opsState.incidents == nil {
		a.opsState.incidents = make(map[string]opsIncident)
	}
	for key, incident := range a.opsState.incidents {
		if _, ok := conditions[key]; ok {
			continue
		}
		sends = append(sends, opsAlertOutbound{
			key:      key,
			content:  "✅ Twitch Live to Discord ops alert recovered: " + incident.message,
			recovery: true,
		})
		delete(a.opsState.incidents, key)
	}
	for key, message := range conditions {
		incident, exists := a.opsState.incidents[key]
		if !exists {
			a.opsState.incidents[key] = opsIncident{active: true, lastSent: now, message: message}
			sends = append(sends, opsAlertOutbound{
				key:     key,
				content: "⚠️ Twitch Live to Discord ops alert: " + message,
			})
			continue
		}
		incident.active = true
		incident.message = message
		if now.Sub(incident.lastSent) >= cooldown {
			incident.lastSent = now
			sends = append(sends, opsAlertOutbound{
				key:     key,
				content: "⚠️ Twitch Live to Discord ops alert: " + message,
			})
		}
		a.opsState.incidents[key] = incident
	}
	a.opsState.active = len(a.opsState.incidents) > 0
	a.opsState.mu.Unlock()

	sort.Slice(sends, func(i, j int) bool { return sends[i].key < sends[j].key })
	for _, send := range sends {
		if err := a.sendOpsWebhook(ctx, ops.WebhookURL, send.content); err != nil {
			a.addActivity(deliveryLevelError, fmt.Sprintf("Could not send an ops alert: %v", err))
			continue
		}
		level := deliveryLevelError
		if send.recovery {
			level = deliveryLevelInfo
		}
		a.addActivity(level, send.content)
		a.recordDelivery(DeliveryRecord{
			Kind:   deliveryKindOpsAlert,
			Level:  level,
			Reason: send.content,
		})
	}
}

func (a *App) maybeSendOpsHeartbeat(ctx context.Context, now time.Time) {
	a.mu.RLock()
	paused := a.cfg.Settings.Paused
	settings := a.cfg.Settings
	a.mu.RUnlock()
	if paused {
		return
	}
	ops := normalizeOpsAlerts(settings.OpsAlerts)
	if ops == nil || strings.TrimSpace(ops.HeartbeatURL) == "" {
		return
	}
	interval := time.Duration(normalizePollSeconds(settings.PollSeconds)) * time.Second

	a.opsState.mu.Lock()
	if !a.opsState.lastHeartbeat.IsZero() && now.Sub(a.opsState.lastHeartbeat) < interval {
		a.opsState.mu.Unlock()
		return
	}
	a.opsState.lastHeartbeat = now
	a.opsState.mu.Unlock()

	if err := a.sendOpsHeartbeat(ctx, ops.HeartbeatURL); err != nil {
		a.addActivity(deliveryLevelError, fmt.Sprintf("Could not send the ops heartbeat: %v", err))
	}
}

func (a *App) sendOpsWebhook(ctx context.Context, webhookURL, content string) error {
	if a.opsPost != nil {
		return a.opsPost(ctx, webhookURL, content)
	}
	payload := struct {
		Content         string `json:"content"`
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}{Content: content}
	payload.AllowedMentions.Parse = []string{}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", userAgent)
	response, err := opsAlertHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("ops webhook returned HTTP %d", response.StatusCode)
	}
	return nil
}

func (a *App) sendOpsHeartbeat(ctx context.Context, heartbeatURL string) error {
	if a.opsHeartbeat != nil {
		return a.opsHeartbeat(ctx, heartbeatURL)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, heartbeatURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := opsAlertHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("heartbeat returned HTTP %d", response.StatusCode)
	}
	return nil
}
