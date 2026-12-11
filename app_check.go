package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// checkChannel keeps the single-channel path used by manual checks and
// existing tests. The scheduled monitor uses the batched runCheck path.
func (a *App) checkChannel(ctx context.Context, channel Channel, webhooks []Webhook) (int, error) {
	user, err := fetchTwitchChannelContext(ctx, channel.Login)
	return a.checkChannelWithUser(ctx, channel, webhooks, user, err)
}

// deliveryRecordFor builds the shared, non-secret identity fields for a
// delivery-history entry. Callers add the outcome-specific kind/level/reason.
func deliveryRecordFor(channel Channel, webhook Webhook, info StreamInfo) DeliveryRecord {
	name := strings.TrimSpace(channel.DisplayName)
	if name == "" {
		name = channel.Login
	}
	return DeliveryRecord{
		ChannelID:    channel.ID,
		ChannelLogin: channel.Login,
		ChannelName:  name,
		WebhookID:    webhook.ID,
		WebhookLabel: webhook.Label,
		StreamID:     info.StreamID,
		Title:        info.Title,
		Game:         info.Game,
	}
}

func (a *App) checkChannelWithUser(ctx context.Context, channel Channel, webhooks []Webhook, user *twitchUser, err error) (int, error) {
	previous := a.statusFor(channel.ID)
	now := time.Now()

	if err == nil && user == nil {
		err = errTwitchChannelNotFound
	}
	if err != nil {
		a.mu.Lock()
		status := previous
		status.LastChecked = now.UTC().Format(time.RFC3339)
		status.Error = err.Error()
		a.statuses[channel.ID] = status
		a.mu.Unlock()
		if previous.Error != err.Error() {
			a.addActivity("error", fmt.Sprintf("Could not check %s: %v", channel.DisplayName, err))
		}
		return 0, err
	}

	status := statusFromUser(user, now)
	a.mu.Lock()
	profileChanged := false
	if index := a.channelIndexLocked(channel.ID); index >= 0 {
		displayName := displayNameFor(user, channel.Login)
		if a.cfg.Channels[index].DisplayName != displayName {
			a.cfg.Channels[index].DisplayName = displayName
			profileChanged = true
		}
		if a.cfg.Channels[index].AvatarURL != user.ProfileImageURL {
			a.cfg.Channels[index].AvatarURL = user.ProfileImageURL
			profileChanged = true
		}
		if a.cfg.Channels[index].BannerURL != user.BannerImageURL {
			a.cfg.Channels[index].BannerURL = user.BannerImageURL
			profileChanged = true
		}
	}
	a.statuses[channel.ID] = status
	if profileChanged {
		a.persistLocked()
	}
	a.mu.Unlock()

	if status.Live && !previous.Live {
		a.addActivity("success", fmt.Sprintf("%s is live on Twitch.", displayNameFor(user, channel.Login)))
	} else if !status.Live && previous.Live {
		a.addActivity("info", fmt.Sprintf("%s went offline.", displayNameFor(user, channel.Login)))
	}

	if !status.Live {
		a.cleanupLiveMessages(ctx, channel, webhooks, streamInfoFromTwitch(user, false), now, "")
		return 0, nil
	}

	info := streamInfoFromTwitch(user, true)
	info.DiscordID = channel.DiscordID

	// A message from an earlier stream may still be present if the app was
	// offline when that stream ended. Clean it up best-effort before posting
	// the new one; a cleanup failure must never block the new alert.
	a.cleanupLiveMessages(ctx, channel, webhooks, info, now, info.StreamID)

	if allowed, reason := evaluateFilters(channel, info, now, time.Local); !allowed {
		a.recordFilterSkip(channel.ID, info.StreamID, reason)
		record := deliveryRecordFor(channel, Webhook{}, info)
		record.Kind = deliveryKindSkipped
		record.Level = deliveryLevelInfo
		record.Reason = reason
		a.recordDelivery(record)
		return 0, nil
	}

	posted := 0
	var postErrors destinationErrors
	for _, destination := range channel.Destinations {
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil || !a.webhookAvailable(webhook.ID) {
			continue
		}
		if destinationRateLimited(destination, time.Now()) {
			continue
		}
		if destination.LastStreamID != "" && destination.LastStreamID == info.StreamID {
			a.markLiveSnapshot(channel.ID, webhook.ID, info)
			a.maybeUpdateLiveMessage(ctx, channel, destination, *webhook, info, now)
			continue
		}

		result, postErr := postDiscordContextWithOptions(ctx, webhook.URL, buildPayloadForDestination(*webhook, &destination, info, now, false), discordWebhookOptions{ThreadID: webhook.ThreadID})
		if postErr != nil {
			a.recordWebhookFailure(webhook.ID, postErr)
			record := deliveryRecordFor(channel, *webhook, info)
			if delay := rateLimitDelay(postErr); delay > 0 {
				a.markDestinationRateLimited(channel.ID, webhook.ID, delay)
				a.addActivity("error", fmt.Sprintf("Rate limited by %s; retrying after %s.", webhook.Label, formatDuration(delay)))
				record.Kind = deliveryKindSkipped
				record.Level = deliveryLevelInfo
				record.Reason = fmt.Sprintf("rate limited; retrying after %s", formatDuration(delay))
			} else {
				a.addActivity("error", fmt.Sprintf("Could not post to %s: %v", webhook.Label, postErr))
				record.Kind = deliveryKindError
				record.Level = deliveryLevelError
				record.Reason = postErr.Error()
			}
			a.recordDelivery(record)
			postErrors = append(postErrors, destinationError{Label: webhook.Label, Err: postErr})
			continue
		}
		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		a.markPosted(channel.ID, webhook.ID, info, result.MessageID, webhook.URL, webhook.ThreadID, now)
		posted++
		a.addActivity("success", fmt.Sprintf("Posted %q to %s.", info.Title, webhook.Label))
		record := deliveryRecordFor(channel, *webhook, info)
		record.Kind = deliveryKindPosted
		record.Level = deliveryLevelSuccess
		record.MessageID = result.MessageID
		record.MessageURL = result.MessageURL()
		a.recordDelivery(record)
	}

	if len(postErrors) > 0 {
		a.mu.Lock()
		status = a.statuses[channel.ID]
		status.Error = postErrors.Error()
		a.statuses[channel.ID] = status
		a.mu.Unlock()
		return posted, postErrors
	}
	return posted, nil
}

// destinationError keeps the failing destination's identity alongside its
// cause so callers can inspect failures instead of parsing one joined string.
type destinationError struct {
	Label string
	Err   error
}

func (e destinationError) Error() string {
	return e.Label + ": " + e.Err.Error()
}

func (e destinationError) Unwrap() error {
	return e.Err
}

type destinationErrors []destinationError

func (e destinationErrors) Error() string {
	parts := make([]string, 0, len(e))
	for _, failure := range e {
		parts = append(parts, failure.Error())
	}
	return strings.Join(parts, " • ")
}

func (e destinationErrors) Unwrap() []error {
	errs := make([]error, 0, len(e))
	for _, failure := range e {
		errs = append(errs, failure.Err)
	}
	return errs
}

// cleanupLiveMessages applies each destination's stream-end policy. When
// keepStreamID is set, records for that stream are left alone (the stream is
// still live). Records for older streams are always cleared after the attempt
// so a failed cleanup cannot hold up the next stream.
func (a *App) cleanupLiveMessages(ctx context.Context, channel Channel, webhooks []Webhook, fallback StreamInfo, now time.Time, keepStreamID string) {
	replacing := keepStreamID != ""
	for _, destination := range channel.Destinations {
		record := destination.LiveMessage
		if record == nil || record.MessageID == "" {
			continue
		}
		if keepStreamID != "" && record.StreamID == keepStreamID {
			continue
		}
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil {
			a.clearLiveMessage(channel.ID, destination.WebhookID)
			continue
		}
		if !webhook.Enabled {
			continue
		}
		mode := normalizeCleanupSettings(webhook.Cleanup).Mode
		if mode == cleanupOff && !replacing {
			// Cleanup is off; leave the original message untouched and forget
			// it so it is not retried forever.
			a.clearLiveMessage(channel.ID, destination.WebhookID)
			continue
		}
		if mode != cleanupOff && destinationRateLimited(destination, time.Now()) {
			continue
		}
		clear, err := a.applyCleanup(ctx, *webhook, destination, fallback, now)
		if err != nil {
			a.recordWebhookFailure(webhook.ID, err)
			delivery := deliveryRecordFor(channel, *webhook, cleanupInfo(record, fallback))
			delivery.Kind = deliveryKindCleaned
			delivery.Level = deliveryLevelError
			delivery.MessageID = record.MessageID
			delivery.Reason = err.Error()
			if delay := rateLimitDelay(err); delay > 0 {
				a.markDestinationRateLimited(channel.ID, webhook.ID, delay)
				a.addActivity("error", fmt.Sprintf("Rate limited while cleaning up the live message in %s; retrying after %s.", webhook.Label, formatDuration(delay)))
				delivery.Reason = fmt.Sprintf("rate limited; retrying after %s", formatDuration(delay))
			} else {
				a.addActivity("error", fmt.Sprintf("Could not %s the live message in %s: %v", cleanupVerb(mode), webhook.Label, err))
			}
			a.recordDelivery(delivery)
		} else if mode != cleanupOff {
			a.clearDestinationRateLimit(channel.ID, webhook.ID)
			message := "Cleaned up the live message in " + webhook.Label + "."
			verb := "cleaned up the live message"
			switch mode {
			case cleanupDelete:
				message = "Deleted the live message in " + webhook.Label + "."
				verb = "deleted the live message"
			case cleanupEdit:
				message = "Updated the live message in " + webhook.Label + "."
				verb = "updated the live message"
			case cleanupPost:
				message = "Posted the ended message in " + webhook.Label + "."
				verb = "posted the ended message"
			}
			a.addActivity("info", message)
			delivery := deliveryRecordFor(channel, *webhook, cleanupInfo(record, fallback))
			delivery.Kind = deliveryKindCleaned
			delivery.Level = deliveryLevelSuccess
			delivery.MessageID = record.MessageID
			delivery.Reason = verb
			a.recordDelivery(delivery)
		}
		if clear || replacing {
			a.clearLiveMessage(channel.ID, destination.WebhookID)
		}
	}
}

func cleanupVerb(mode string) string {
	switch mode {
	case cleanupDelete:
		return "delete"
	case cleanupEdit:
		return "update"
	case cleanupPost:
		return "post the ended message for"
	default:
		return "clean up"
	}
}

// applyCleanup returns whether the stored record can be forgotten. Transient
// failures keep it for the next check; permanent credential/target failures
// drop it so the app does not hammer Discord.
func (a *App) applyCleanup(ctx context.Context, webhook Webhook, destination Destination, fallback StreamInfo, now time.Time) (bool, error) {
	record := destination.LiveMessage
	if record == nil || record.MessageID == "" {
		return true, nil
	}
	cleanup := normalizeCleanupSettings(webhook.Cleanup)
	targetURL := firstNonEmpty(record.WebhookURL, webhook.URL)
	if targetURL == "" {
		return true, errors.New("the original webhook URL is no longer available")
	}
	// An empty stored thread ID means the original post was in the main
	// channel. Do not fall back to the current destination thread setting,
	// which may have changed after the post was created.
	threadID := record.ThreadID
	info := cleanupInfo(record, fallback)

	switch cleanup.Mode {
	case cleanupDelete:
		if err := deleteDiscordContext(ctx, targetURL, record.MessageID, threadID); err != nil {
			return cleanupClearOnError(err), err
		}
		return true, nil
	case cleanupEdit:
		template := routeTemplateFor(webhook, &destination)
		if cleanup.Template != nil {
			template = *cleanup.Template
		}
		payload := buildPayloadWithTemplate(webhook, template, info, now, false)
		payload.Username = ""
		payload.AvatarURL = ""
		if _, err := editDiscordContext(ctx, targetURL, record.MessageID, payload, threadID); err != nil {
			return cleanupClearOnError(err), err
		}
		return true, nil
	case cleanupPost:
		template := routeTemplateFor(webhook, &destination)
		if cleanup.Template != nil {
			template = *cleanup.Template
		}
		payload := buildPayloadWithTemplate(webhook, template, info, now, false)
		if _, err := postDiscordContextWithOptions(ctx, targetURL, payload, discordWebhookOptions{ThreadID: threadID}); err != nil {
			return cleanupClearOnError(err), err
		}
		return true, nil
	default:
		return true, nil
	}
}

func cleanupClearOnError(err error) bool {
	var httpErr *discordHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode >= 400 && httpErr.StatusCode < 500 && httpErr.StatusCode != http.StatusTooManyRequests
	}
	return false
}

func cleanupInfo(record *LiveMessage, fallback StreamInfo) StreamInfo {
	info := fallback
	info.Live = false
	if record == nil {
		return info
	}
	if record.StreamID != "" {
		info.StreamID = record.StreamID
	}
	if record.Title != "" {
		info.Title = record.Title
	}
	if record.Game != "" {
		info.Game = record.Game
	}
	if record.StartedAt != "" {
		info.StartedAt = parseTime(record.StartedAt)
	}
	if record.VODURL != "" {
		info.VODURL = record.VODURL
	}
	return info
}

func (a *App) maybeUpdateLiveMessage(ctx context.Context, channel Channel, destination Destination, webhook Webhook, info StreamInfo, now time.Time) {
	channelID := channel.ID
	if webhook.UpdateSeconds <= 0 {
		return
	}
	if destinationRateLimited(destination, time.Now()) {
		return
	}
	record := destination.LiveMessage
	if record == nil || record.MessageID == "" || record.StreamID != info.StreamID {
		return
	}
	interval := time.Duration(normalizeUpdateSeconds(webhook.UpdateSeconds)) * time.Second
	if last := parseTime(record.LastEditedAt); !last.IsZero() && now.Sub(last) < interval {
		return
	}
	targetURL := firstNonEmpty(record.WebhookURL, webhook.URL)
	if targetURL == "" {
		return
	}
	threadID := record.ThreadID
	payload := buildPayloadForDestination(webhook, &destination, info, now, false)
	payload.Username = ""
	payload.AvatarURL = ""
	result, err := editDiscordContext(ctx, targetURL, record.MessageID, payload, threadID)
	if err != nil {
		a.recordWebhookFailure(webhook.ID, err)
		delivery := deliveryRecordFor(channel, webhook, info)
		delivery.Kind = deliveryKindEdited
		delivery.Level = deliveryLevelError
		delivery.MessageID = record.MessageID
		delivery.Reason = err.Error()
		if delay := rateLimitDelay(err); delay > 0 {
			a.markDestinationRateLimited(channelID, webhook.ID, delay)
			a.addActivity("error", fmt.Sprintf("Rate limited updating the live message in %s; retrying after %s.", webhook.Label, formatDuration(delay)))
			delivery.Reason = fmt.Sprintf("rate limited; retrying after %s", formatDuration(delay))
		} else {
			if cleanupClearOnError(err) {
				a.clearLiveMessage(channelID, webhook.ID)
			}
			a.addActivity("error", fmt.Sprintf("Could not update the live message in %s: %v", webhook.Label, err))
		}
		a.recordDelivery(delivery)
		return
	}
	a.clearDestinationRateLimit(channelID, webhook.ID)
	a.recordWebhookSuccess(webhook.ID)
	a.markDestinationEdited(channelID, webhook.ID, now)
	a.addActivity("info", fmt.Sprintf("Updated the live message in %s.", webhook.Label))
	delivery := deliveryRecordFor(channel, webhook, info)
	delivery.Kind = deliveryKindEdited
	delivery.Level = deliveryLevelSuccess
	delivery.MessageID = result.MessageID
	delivery.MessageURL = result.MessageURL()
	a.recordDelivery(delivery)
}

func (a *App) markPosted(channelID, webhookID string, info StreamInfo, messageID, messageURL, threadID string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if index := a.channelIndexLocked(channelID); index >= 0 {
		for i := range a.cfg.Channels[index].Destinations {
			destination := &a.cfg.Channels[index].Destinations[i]
			if destination.WebhookID == webhookID {
				timestamp := now.UTC().Format(time.RFC3339)
				destination.LastStreamID = info.StreamID
				destination.LastPostedAt = timestamp
				destination.RetryUntil = ""
				if messageID != "" {
					destination.LiveMessage = &LiveMessage{
						MessageID:    messageID,
						WebhookURL:   messageURL,
						ThreadID:     threadID,
						StreamID:     info.StreamID,
						Title:        info.Title,
						Game:         info.Game,
						VODURL:       info.VODURL,
						StartedAt:    formatOptionalTime(info.StartedAt),
						PostedAt:     timestamp,
						LastEditedAt: timestamp,
					}
				}
				break
			}
		}
		a.cfg.Channels[index].LastAlertAt = now.UTC().Format(time.RFC3339)
		a.cfg.Channels[index].LastAlertDate = now.Local().Format("2006-01-02")
		a.cfg.Channels[index].LastAlertStreamID = info.StreamID
	}
	_ = a.persistLocked()
}

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func (a *App) markLiveSnapshot(channelID, webhookID string, info StreamInfo) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return
	}
	for i := range a.cfg.Channels[index].Destinations {
		destination := &a.cfg.Channels[index].Destinations[i]
		if destination.WebhookID != webhookID || destination.LiveMessage == nil {
			continue
		}
		record := destination.LiveMessage
		if record.StreamID != info.StreamID {
			return
		}
		changed := false
		if info.Title != "" && record.Title != info.Title {
			record.Title = info.Title
			changed = true
		}
		if info.Game != "" && record.Game != info.Game {
			record.Game = info.Game
			changed = true
		}
		if info.VODURL != "" && record.VODURL != info.VODURL {
			record.VODURL = info.VODURL
			changed = true
		}
		if started := formatOptionalTime(info.StartedAt); started != "" && record.StartedAt != started {
			record.StartedAt = started
			changed = true
		}
		if changed {
			_ = a.persistLocked()
		}
		return
	}
}
