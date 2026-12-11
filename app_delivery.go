package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (a *App) markDestinationEdited(channelID, webhookID string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return
	}
	for i := range a.cfg.Channels[index].Destinations {
		destination := &a.cfg.Channels[index].Destinations[i]
		if destination.WebhookID == webhookID && destination.LiveMessage != nil {
			destination.LiveMessage.LastEditedAt = now.UTC().Format(time.RFC3339)
			destination.RetryUntil = ""
			_ = a.persistLocked()
			return
		}
	}
}

func destinationRateLimited(destination Destination, now time.Time) bool {
	value := strings.TrimSpace(destination.RetryUntil)
	if value == "" {
		return false
	}
	until, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return false
	}
	return until.After(now)
}

func rateLimitDelay(err error) time.Duration {
	var httpErr *discordHTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTooManyRequests {
		return 0
	}
	delay := httpErr.RetryAfter
	if delay <= 0 {
		delay = discordDefaultRetryIn
	}
	if delay > discordMaxDefer {
		delay = discordMaxDefer
	}
	return delay
}

func (a *App) markDestinationRateLimited(channelID, webhookID string, delay time.Duration) {
	if delay <= 0 {
		return
	}
	if delay > discordMaxDefer {
		delay = discordMaxDefer
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return
	}
	for i := range a.cfg.Channels[index].Destinations {
		destination := &a.cfg.Channels[index].Destinations[i]
		if destination.WebhookID == webhookID {
			destination.RetryUntil = time.Now().Add(delay).UTC().Format(time.RFC3339)
			_ = a.persistLocked()
			return
		}
	}
}

func (a *App) clearDestinationRateLimit(channelID, webhookID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return
	}
	for i := range a.cfg.Channels[index].Destinations {
		destination := &a.cfg.Channels[index].Destinations[i]
		if destination.WebhookID == webhookID && destination.RetryUntil != "" {
			destination.RetryUntil = ""
			_ = a.persistLocked()
			return
		}
	}
}

func (a *App) clearLiveMessage(channelID, webhookID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return
	}
	for i := range a.cfg.Channels[index].Destinations {
		destination := &a.cfg.Channels[index].Destinations[i]
		if destination.WebhookID == webhookID && destination.LiveMessage != nil {
			destination.LiveMessage = nil
			_ = a.persistLocked()
			return
		}
	}
}

func (a *App) webhookAvailable(id string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	index := a.webhookIndexLocked(id)
	if index < 0 {
		return false
	}
	webhook := a.cfg.Webhooks[index]
	return webhook.Enabled && !webhook.Invalid
}

func (a *App) recordWebhookSuccess(id string) {
	now := time.Now().UTC().Format(time.RFC3339)
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.webhookIndexLocked(id)
	if index < 0 {
		return
	}
	webhook := &a.cfg.Webhooks[index]
	webhook.LastSuccessAt = now
	webhook.LastError = ""
	webhook.LastErrorAt = ""
	webhook.ConsecutiveFailures = 0
	webhook.Invalid = false
	_ = a.persistLocked()
}

func (a *App) recordWebhookFailure(id string, err error) {
	now := time.Now().UTC().Format(time.RFC3339)
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.webhookIndexLocked(id)
	if index < 0 {
		return
	}
	webhook := &a.cfg.Webhooks[index]
	webhook.LastError = truncateText(err.Error(), 300)
	webhook.LastErrorAt = now
	webhook.ConsecutiveFailures++
	if isPermanentDiscordError(err) {
		webhook.Invalid = true
	}
	_ = a.persistLocked()
}

func (a *App) recordFilterSkip(channelID, streamID, reason string) {
	a.mu.Lock()
	status, ok := a.statuses[channelID]
	changed := !ok || status.FilteredStreamID != streamID
	status.FilterReason = reason
	status.FilteredStreamID = streamID
	a.statuses[channelID] = status
	name := channelID
	if index := a.channelIndexLocked(channelID); index >= 0 {
		name = a.cfg.Channels[index].DisplayName
	}
	a.mu.Unlock()

	if changed {
		a.addActivity("info", fmt.Sprintf("Skipped alert for %s: %s.", name, reason))
	}
}
