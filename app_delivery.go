package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
)

// mutateChannelDestination finds one destination under the write lock, applies
// fn to the owning channel and destination, and persists once when fn reports
// a change. It reports whether the destination existed and changed. Persistence
// failures are always recorded in the activity feed by persistLocked.
func (a *App) mutateChannelDestination(channelID, webhookID string, fn func(*Channel, *Destination) bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return false
	}
	for i := range a.cfg.Channels[index].Destinations {
		destination := &a.cfg.Channels[index].Destinations[i]
		if destination.WebhookID != webhookID {
			continue
		}
		if !fn(&a.cfg.Channels[index], destination) {
			return false
		}
		_ = a.persistLocked()
		return true
	}
	return false
}

// mutateDestination is the destination-only form of mutateChannelDestination.
func (a *App) mutateDestination(channelID, webhookID string, fn func(*Destination) bool) bool {
	return a.mutateChannelDestination(channelID, webhookID, func(_ *Channel, destination *Destination) bool {
		return fn(destination)
	})
}

func (a *App) markDestinationEdited(channelID, webhookID string, now time.Time) {
	a.mutateDestination(channelID, webhookID, func(destination *Destination) bool {
		if destination.LiveMessage == nil {
			return false
		}
		destination.LiveMessage.LastEditedAt = now.UTC().Format(time.RFC3339)
		destination.RetryUntil = ""
		return true
	})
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
	a.mutateDestination(channelID, webhookID, func(destination *Destination) bool {
		destination.RetryUntil = time.Now().Add(delay).UTC().Format(time.RFC3339)
		return true
	})
}

func (a *App) clearDestinationRateLimit(channelID, webhookID string) {
	a.mutateDestination(channelID, webhookID, func(destination *Destination) bool {
		if destination.RetryUntil == "" {
			return false
		}
		destination.RetryUntil = ""
		return true
	})
}

func (a *App) clearLiveMessage(channelID, webhookID string) {
	a.mutateDestination(channelID, webhookID, func(destination *Destination) bool {
		if destination.LiveMessage == nil {
			return false
		}
		destination.LiveMessage = nil
		return true
	})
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

// deliveryFailure describes how one Discord operation should be recorded.
type deliveryFailure struct {
	Kind             string
	Level            LogLevel
	RateKind         string
	RateLevel        LogLevel
	MessageID        string
	ClearOnPermanent bool
	Operation        string
	RateLabel        string
}

func postFailure() deliveryFailure {
	return deliveryFailure{
		Kind:      deliveryKindError,
		Level:     deliveryLevelError,
		RateKind:  deliveryKindSkipped,
		RateLevel: deliveryLevelInfo,
		Operation: "post to",
		RateLabel: "by",
	}
}

func cleanupFailure(mode CleanupMode, messageID string) deliveryFailure {
	return deliveryFailure{
		Kind:      deliveryKindCleaned,
		Level:     deliveryLevelError,
		MessageID: messageID,
		Operation: cleanupVerb(mode) + " the live message in",
		RateLabel: "while cleaning up the live message in",
	}
}

func editFailure(messageID string) deliveryFailure {
	return deliveryFailure{
		Kind:             deliveryKindEdited,
		Level:            deliveryLevelError,
		MessageID:        messageID,
		ClearOnPermanent: true,
		Operation:        "update the live message in",
		RateLabel:        "updating the live message in",
	}
}

// recordDiscordFailure applies the shared failure policy for posts, cleanups,
// and edits: webhook health, rate-limit deferral, activity, and history.
func (a *App) recordDiscordFailure(channel Channel, webhook Webhook, info StreamInfo, failure deliveryFailure, err error) {
	a.recordWebhookFailure(webhook.ID, err)
	delivery := deliveryRecordFor(channel, webhook, info)
	delivery.Kind = failure.Kind
	delivery.Level = failure.Level
	delivery.MessageID = failure.MessageID
	delivery.Reason = err.Error()
	if delay := rateLimitDelay(err); delay > 0 {
		a.markDestinationRateLimited(channel.ID, webhook.ID, delay)
		a.addActivity(deliveryLevelError, fmt.Sprintf("Rate limited %s %s; retrying after %s.", failure.RateLabel, webhook.Label, formatutil.Duration(delay)))
		if failure.RateKind != "" {
			delivery.Kind = failure.RateKind
		}
		if failure.RateLevel != "" {
			delivery.Level = failure.RateLevel
		}
		delivery.Reason = fmt.Sprintf("rate limited; retrying after %s", formatutil.Duration(delay))
	} else {
		if failure.ClearOnPermanent && cleanupClearOnError(err) {
			a.clearLiveMessage(channel.ID, webhook.ID)
		}
		a.addActivity(deliveryLevelError, fmt.Sprintf("Could not %s %s: %v", failure.Operation, webhook.Label, err))
	}
	a.recordDelivery(delivery)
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
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Skipped alert for %s: %s.", name, reason))
	}
}
