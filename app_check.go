package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
)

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

func (a *App) checkChannelFetched(ctx context.Context, channel Channel, webhooks []Webhook, user *twitchUser, err error) (int, error) {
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
			a.addActivity(deliveryLevelError, fmt.Sprintf("Could not check %s: %v", channel.DisplayName, err))
		}
		return 0, err
	}

	status := statusFromUser(user, now)
	a.applyChannelStatus(channel, user, status)

	if status.Live && !previous.Live {
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("%s is live on Twitch.", displayNameFor(user, channel.Login)))
	} else if !status.Live && previous.Live {
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("%s went offline.", displayNameFor(user, channel.Login)))
	}

	a.processEndedRecords(ctx, channel, webhooks, user, now)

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

	posted, postErrors := a.deliverToDestinations(ctx, channel, webhooks, info, now, previous)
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

// applyChannelStatus stores the latest Twitch status and syncs profile fields.
func (a *App) applyChannelStatus(channel Channel, user *twitchUser, status ChannelStatus) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if index := a.channelIndexLocked(channel.ID); index >= 0 {
		changed := false
		displayName := displayNameFor(user, channel.Login)
		if a.cfg.Channels[index].DisplayName != displayName {
			a.cfg.Channels[index].DisplayName = displayName
			changed = true
		}
		if a.cfg.Channels[index].AvatarURL != user.ProfileImageURL {
			a.cfg.Channels[index].AvatarURL = user.ProfileImageURL
			changed = true
		}
		if a.cfg.Channels[index].BannerURL != user.BannerImageURL {
			a.cfg.Channels[index].BannerURL = user.BannerImageURL
			changed = true
		}
		if changed {
			_ = a.persistLocked()
		}
	}
	a.statuses[channel.ID] = status
}

// deliverToDestinations posts or updates every eligible destination for one live stream.
func (a *App) deliverToDestinations(ctx context.Context, channel Channel, webhooks []Webhook, info StreamInfo, now time.Time, previous ChannelStatus) (int, destinationErrors) {
	posted := 0
	var postErrors destinationErrors
	for _, destination := range channel.Destinations {
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil || !webhook.Enabled || webhook.Invalid {
			continue
		}
		if allowed, reason := MatchRouteFilters(channel, destination, info, now); !allowed {
			record := deliveryRecordFor(channel, *webhook, info)
			record.Kind = deliveryKindFiltered
			record.Level = deliveryLevelInfo
			record.Reason = "route filter: " + reason
			a.recordDelivery(record)
			continue
		}
		if destinationRateLimited(destination, time.Now()) {
			continue
		}
		route := routeSettingsFor(destination, *webhook, info.Game)
		if destination.LastStreamID != "" && destination.LastStreamID == info.StreamID {
			changed := liveSnapshotChanged(destination.LiveMessage, info)
			edited := a.updateLiveMessageIfNeeded(ctx, channel, destination, *webhook, route, info, now, changed)
			if edited || !(webhook.UpdateOnChange && changed) {
				a.markLiveSnapshot(channel.ID, webhook.ID, info)
			}
			a.maybePostMilestones(ctx, channel, destination, *webhook, route, info, previous, now)
			continue
		}

		payload, _ := buildDeliveryPayload(*webhook, route, channel, info, now, false)
		options := threadPostOptions(route, *webhook, info, now)
		result, postErr := postDiscordContextWithOptions(a.discordLimiter, ctx, webhook.URL, payload, options)
		if postErr != nil {
			a.recordDiscordFailure(channel, *webhook, info, postFailure(), postErr)
			postErrors = append(postErrors, destinationError{Label: webhook.Label, Err: postErr})
			continue
		}
		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		threadID := postedThreadID(route, options, result)
		a.markPosted(channel.ID, webhook.ID, info, result.MessageID, webhook.URL, threadID, now, payloadPinged(payload))
		posted++
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("Posted %q to %s.", info.Title, webhook.Label))
		record := deliveryRecordFor(channel, *webhook, info)
		record.Kind = deliveryKindPosted
		record.Level = deliveryLevelSuccess
		record.MessageID = result.MessageID
		record.MessageURL = result.MessageURL()
		a.recordDelivery(record)
	}
	return posted, postErrors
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
		info := cleanupInfo(record, fallback)
		route := routeSettingsFor(destination, *webhook, info.Game)
		mode := route.Cleanup.Mode
		if mode == cleanupOff && !replacing {
			// Cleanup is off; leave the original message untouched and forget
			// it so it is not retried forever.
			a.clearLiveMessage(channel.ID, destination.WebhookID)
			continue
		}
		if mode != cleanupOff && destinationRateLimited(destination, time.Now()) {
			continue
		}
		clear, err := a.applyCleanup(ctx, channel, *webhook, destination, route, fallback, now)
		if err != nil {
			a.recordDiscordFailure(channel, *webhook, info, cleanupFailure(mode, record.MessageID), err)
		} else if mode != cleanupOff {
			a.clearDestinationRateLimit(channel.ID, webhook.ID)
			copy := cleanupCopyFor(mode)
			a.addActivity(deliveryLevelInfo, fmt.Sprintf(copy.doneMessage, webhook.Label))
			verb := copy.doneVerb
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

// cleanupCopy centralizes the user-facing wording for each cleanup mode.
type cleanupCopy struct {
	doneMessage string
	doneVerb    string
	failureVerb string
}

func cleanupCopyFor(mode CleanupMode) cleanupCopy {
	switch mode {
	case cleanupDelete:
		return cleanupCopy{"Deleted the live message in %s.", "deleted the live message", "delete"}
	case cleanupEdit:
		return cleanupCopy{"Updated the live message in %s.", "updated the live message", "update"}
	case cleanupPost:
		return cleanupCopy{"Posted the ended message in %s.", "posted the ended message", "post the ended message for"}
	default:
		return cleanupCopy{"Cleaned up the live message in %s.", "cleaned up the live message", "clean up"}
	}
}

func cleanupVerb(mode CleanupMode) string {
	return cleanupCopyFor(mode).failureVerb
}

// cleanupPayload resolves the cleanup template once for edit/post modes.
func cleanupPayload(webhook Webhook, route routeSettings, cleanup CleanupSettings, info StreamInfo, now time.Time) discordWebhookPayload {
	template := normalizeTemplate(route.Template)
	if cleanup.Template != nil {
		template = *normalizeEndedTemplate(*cleanup.Template)
	}
	payloadRoute := route
	payloadRoute.Template = template
	payload := buildPayloadForRoute(webhook, payloadRoute, info, now, false, mentionPlan{})
	payload.AllowedMentions = &discordAllowedMentions{Parse: []string{}}
	return payload
}

// applyCleanup returns whether the stored record can be forgotten. Transient
// failures keep it for the next check; permanent credential/target failures
// drop it so the app does not hammer Discord.
func (a *App) applyCleanup(ctx context.Context, channel Channel, webhook Webhook, destination Destination, route routeSettings, fallback StreamInfo, now time.Time) (bool, error) {
	record := destination.LiveMessage
	if record == nil || record.MessageID == "" {
		return true, nil
	}
	cleanup := route.Cleanup
	targetURL := formatutil.FirstNonEmpty(record.WebhookURL, webhook.URL)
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
		if err := deleteDiscordContext(a.discordLimiter, ctx, targetURL, record.MessageID, threadID); err != nil {
			return cleanupClearOnError(err), err
		}
		return true, nil
	case cleanupEdit:
		payload := cleanupPayload(webhook, route, cleanup, info, now)
		payload.Username = ""
		payload.AvatarURL = ""
		result, err := editDiscordContext(a.discordLimiter, ctx, targetURL, record.MessageID, payload, threadID)
		if err != nil {
			return cleanupClearOnError(err), err
		}
		messageID := result.MessageID
		if messageID == "" {
			messageID = record.MessageID
		}
		a.recordEndedCleanup(channel, destination, webhook, cleanup, record, info, messageID, targetURL, threadID, now)
		return true, nil
	case cleanupPost:
		payload := cleanupPayload(webhook, route, cleanup, info, now)
		result, err := postDiscordContextWithOptions(a.discordLimiter, ctx, targetURL, payload, discordWebhookOptions{ThreadID: threadID})
		if err != nil {
			return cleanupClearOnError(err), err
		}
		a.recordEndedCleanup(channel, destination, webhook, cleanup, record, info, result.MessageID, targetURL, threadID, now)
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

// liveSnapshotChanged reports whether the current stream title or game
// differ from the snapshot stored for the posted live message.
func liveSnapshotChanged(record *LiveMessage, info StreamInfo) bool {
	if record == nil {
		return false
	}
	return strings.TrimSpace(record.Title) != strings.TrimSpace(info.Title) ||
		strings.TrimSpace(record.Game) != strings.TrimSpace(info.Game)
}

func (a *App) updateLiveMessageIfNeeded(ctx context.Context, channel Channel, destination Destination, webhook Webhook, route routeSettings, info StreamInfo, now time.Time, changed bool) bool {
	if destinationRateLimited(destination, time.Now()) {
		return false
	}
	record := destination.LiveMessage
	if record == nil || record.MessageID == "" || record.StreamID != info.StreamID {
		return false
	}
	immediate := webhook.UpdateOnChange && changed
	interval := time.Duration(normalizeUpdateSeconds(webhook.UpdateSeconds)) * time.Second
	if !immediate {
		if interval <= 0 {
			return false
		}
		if last := parseTime(record.LastEditedAt); !last.IsZero() && now.Sub(last) < interval {
			return false
		}
	}
	targetURL := formatutil.FirstNonEmpty(record.WebhookURL, webhook.URL)
	if targetURL == "" {
		return false
	}
	threadID := record.ThreadID
	payload, _ := buildDeliveryPayload(webhook, route, channel, info, now, false)
	payload.Username = ""
	payload.AvatarURL = ""
	// Edits must never ping, even if the rendered text still contains a
	// streamer or role mention token.
	payload.AllowedMentions = &discordAllowedMentions{Parse: []string{}}
	result, err := editDiscordContext(a.discordLimiter, ctx, targetURL, record.MessageID, payload, threadID)
	if err != nil {
		a.recordDiscordFailure(channel, webhook, info, editFailure(record.MessageID), err)
		return false
	}
	a.clearDestinationRateLimit(channel.ID, webhook.ID)
	a.recordWebhookSuccess(webhook.ID)
	a.markDestinationEdited(channel.ID, webhook.ID, now)
	a.addActivity(deliveryLevelInfo, fmt.Sprintf("Updated the live message in %s.", webhook.Label))
	delivery := deliveryRecordFor(channel, webhook, info)
	delivery.Kind = deliveryKindEdited
	delivery.Level = deliveryLevelSuccess
	delivery.MessageID = result.MessageID
	delivery.MessageURL = result.MessageURL()
	a.recordDelivery(delivery)
	return true
}

func (a *App) markPosted(channelID, webhookID string, info StreamInfo, messageID, messageURL, threadID string, now time.Time, pinged bool) {
	a.mutateChannelDestination(channelID, webhookID, func(channel *Channel, destination *Destination) bool {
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
		channel.LastAlertAt = timestamp
		channel.LastAlertDate = now.Local().Format("2006-01-02")
		channel.LastAlertStreamID = info.StreamID
		if pinged {
			channel.LastPingDate = now.Local().Format("2006-01-02")
			channel.LastPingAt = timestamp
		}
		return true
	})
}

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func (a *App) markLiveSnapshot(channelID, webhookID string, info StreamInfo) {
	a.mutateChannelDestination(channelID, webhookID, func(_ *Channel, destination *Destination) bool {
		record := destination.LiveMessage
		if record == nil || record.StreamID != info.StreamID {
			return false
		}
		changed := formatutil.SetStringIfNotEmpty(&record.VODURL, info.VODURL)
		changed = formatutil.SetStringIfNotEmpty(&record.StartedAt, formatOptionalTime(info.StartedAt)) || changed
		if title := strings.TrimSpace(info.Title); record.Title != title {
			record.Title = title
			changed = true
		}
		if game := strings.TrimSpace(info.Game); record.Game != game {
			record.Game = game
			changed = true
		}
		return changed
	})
}
