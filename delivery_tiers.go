package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
	"unicode/utf8"
)

const (
	maxForumThreadNameLength = 100
	maxEndedAttempts         = 20
)

// mentionPlan records whether the streamer and role pings survive the
// webhook's mention policy for one message. Rendering and allowed_mentions
// both read this plan so visible mentions and pings always agree.
type mentionPlan struct {
	Streamer bool
	Roles    bool
}

func mentionPlanFor(webhook Webhook, template Template, info StreamInfo, channel Channel, now time.Time) mentionPlan {
	template = normalizeTemplate(template)
	plan := mentionPlan{
		Streamer: streamerPingEnabled(template),
		Roles:    rolePingEnabled(template),
	}
	rules := normalizeMentionRules(webhook.MentionRules)
	if rules == nil {
		return plan
	}
	switch rules.Policy {
	case "none":
		plan.Streamer = false
		plan.Roles = false
	case "always", "first_of_day":
		if !mentionRulesAllow(rules, info, channel, now) {
			plan.Streamer = false
			plan.Roles = false
		}
	}
	return plan
}

func mentionRulesAllow(rules *MentionRules, info StreamInfo, channel Channel, now time.Time) bool {
	if len(rules.Games) > 0 {
		game := strings.TrimSpace(info.Game)
		allowed := false
		for _, candidate := range rules.Games {
			if game != "" && strings.EqualFold(strings.TrimSpace(candidate), game) {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	if rules.CooldownMinutes > 0 && strings.TrimSpace(channel.LastPingAt) != "" {
		if last, err := time.Parse(time.RFC3339, strings.TrimSpace(channel.LastPingAt)); err == nil && !last.IsZero() {
			if now.Sub(last) < time.Duration(rules.CooldownMinutes)*time.Minute {
				return false
			}
		}
	}
	if rules.Policy == "first_of_day" {
		if strings.TrimSpace(channel.LastPingDate) == now.Local().Format("2006-01-02") {
			return false
		}
	}
	return true
}

// payloadPinged reports whether a built payload will actually notify a
// streamer or role: an allowed user/role ID AND its mention text present.
func payloadPinged(payload discordWebhookPayload) bool {
	if payload.AllowedMentions == nil {
		return false
	}
	var needles []string
	for _, id := range payload.AllowedMentions.Users {
		if id = strings.TrimSpace(id); id != "" {
			needles = append(needles, "<@"+id+">")
		}
	}
	for _, id := range payload.AllowedMentions.Roles {
		if id = strings.TrimSpace(id); id != "" {
			needles = append(needles, "<@&"+id+">")
		}
	}
	if len(needles) == 0 {
		return false
	}
	text := discordPayloadText(payload)
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func discordPayloadText(payload discordWebhookPayload) string {
	var parts []string
	if payload.Content != "" {
		parts = append(parts, payload.Content)
	}
	for _, embed := range payload.Embeds {
		parts = append(parts, embed.Title, embed.Description)
		if embed.Footer != nil {
			parts = append(parts, embed.Footer.Text)
		}
		if embed.Author != nil {
			parts = append(parts, embed.Author.Name)
		}
		for _, field := range embed.Fields {
			parts = append(parts, field.Name, field.Value)
		}
	}
	return strings.Join(parts, "\n")
}

// renderThreadName renders a forum thread name from the stream template and
// clamps it to Discord's limit. An all-empty render falls back to the stream
// title and then the streamer name.
func renderThreadName(raw string, info StreamInfo, webhook Webhook, template Template, now time.Time) string {
	rendered := strings.TrimSpace(renderMessageWithPlan(raw, info, webhook, template, now, mentionPlan{}))
	rendered = strings.Join(strings.Fields(rendered), " ")
	if rendered == "" {
		rendered = strings.TrimSpace(info.Title)
	}
	if rendered == "" {
		rendered = strings.TrimSpace(info.Streamer)
	}
	if rendered == "" {
		rendered = "Live stream"
	}
	if utf8.RuneCountInString(rendered) > maxForumThreadNameLength {
		rendered = string([]rune(rendered)[:maxForumThreadNameLength])
	}
	return rendered
}

// threadPostOptions turns resolved route settings into the Discord post
// options. An explicit thread ID always wins; otherwise a non-empty thread
// name creates a forum thread.
func threadPostOptions(route routeSettings, webhook Webhook, info StreamInfo, now time.Time) discordWebhookOptions {
	if route.ThreadID != "" {
		return discordWebhookOptions{ThreadID: route.ThreadID}
	}
	if strings.TrimSpace(route.ThreadName) == "" {
		return discordWebhookOptions{}
	}
	return discordWebhookOptions{ThreadName: renderThreadName(route.ThreadName, info, webhook, route.Template, now)}
}

// postedThreadID resolves the thread target to persist after a post. A forum
// post's returned channel ID becomes the thread ID for later edits/cleanup.
func postedThreadID(route routeSettings, options discordWebhookOptions, result discordPostResult) string {
	if route.ThreadID != "" {
		return route.ThreadID
	}
	if options.ThreadName == "" {
		return ""
	}
	if id, err := normalizeDiscordID(result.ChannelID); err == nil {
		return id
	}
	return ""
}

// buildDeliveryPayload renders a destination payload together with the
// mention plan that shaped it.
func buildDeliveryPayload(webhook Webhook, route routeSettings, channel Channel, info StreamInfo, now time.Time, example bool) (discordWebhookPayload, mentionPlan) {
	plan := mentionPlanFor(webhook, route.Template, info, channel, now)
	return buildPayloadForRoute(webhook, route, info, now, example, plan), plan
}

// previousViewersKnown reports whether the previous check observed the same
// stream and therefore has a comparable viewer baseline.
func previousViewersKnown(previous ChannelStatus, info StreamInfo) bool {
	if !previous.Live || info.StartedAt.IsZero() {
		return false
	}
	started := parseTime(previous.StartedAt)
	return !started.IsZero() && started.Equal(info.StartedAt)
}

// maybePostMilestones posts a short celebratory message for each configured
// viewer milestone crossed upward since the previous check. Unknown baselines
// (first check of a stream) never fire.
func (a *App) maybePostMilestones(ctx context.Context, channel Channel, destination Destination, webhook Webhook, route routeSettings, info StreamInfo, previous ChannelStatus, now time.Time) {
	milestones := normalizeMilestones(webhook.ViewerMilestones)
	if len(milestones) == 0 || !info.Live {
		return
	}
	record := destination.LiveMessage
	if record == nil || record.StreamID != info.StreamID {
		return
	}
	if !previousViewersKnown(previous, info) {
		return
	}
	for _, milestone := range milestones {
		if containsInt(record.MilestonesSent, milestone) {
			continue
		}
		if !(previous.Viewers < milestone && milestone <= info.Viewers) {
			continue
		}
		if err := a.postMilestone(ctx, destination, webhook, route, info, milestone, now); err != nil {
			a.recordDiscordFailure(channel, webhook, info, milestoneFailure(), err)
			continue
		}
		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		a.mutateDestination(channel.ID, webhook.ID, func(destination *Destination) bool {
			if destination.LiveMessage == nil || destination.LiveMessage.StreamID != info.StreamID {
				return false
			}
			if containsInt(destination.LiveMessage.MilestonesSent, milestone) {
				return false
			}
			sent := append([]int(nil), destination.LiveMessage.MilestonesSent...)
			sent = append(sent, milestone)
			destination.LiveMessage.MilestonesSent = normalizeMilestones(sent)
			return true
		})
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("%s passed %s viewers in %s.", info.Streamer, formatutil.Count(milestone), webhook.Label))
		delivery := deliveryRecordFor(channel, webhook, info)
		delivery.Kind = deliveryKindMilestone
		delivery.Level = deliveryLevelSuccess
		delivery.Reason = fmt.Sprintf("passed %s viewers", formatutil.Count(milestone))
		a.recordDelivery(delivery)
	}
}

func (a *App) postMilestone(ctx context.Context, destination Destination, webhook Webhook, route routeSettings, info StreamInfo, milestone int, now time.Time) error {
	record := destination.LiveMessage
	if record == nil {
		return errors.New("the live message is no longer tracked")
	}
	targetURL := formatutil.FirstNonEmpty(record.WebhookURL, webhook.URL)
	if targetURL == "" {
		return errors.New("the original webhook URL is no longer available")
	}
	payload := milestonePayload(webhook, route, info, milestone, now)
	_, err := postDiscordContextWithOptions(a.discordLimiter, ctx, targetURL, payload, discordWebhookOptions{ThreadID: record.ThreadID})
	return err
}

func milestonePayload(webhook Webhook, route routeSettings, info StreamInfo, milestone int, now time.Time) discordWebhookPayload {
	template := normalizeTemplate(route.Template)
	color := 0
	if parsed, err := parseHexColor(template.Color); err == nil {
		color = parsed
	}
	text := fmt.Sprintf("🎉 %s just passed %s viewers! (now %s)", info.Streamer, formatutil.Count(milestone), formatutil.Count(info.Viewers))
	embed := discordEmbed{
		Description: text,
		Color:       color,
		Timestamp:   now.UTC().Format(time.RFC3339),
	}
	if footer := strings.TrimSpace(renderMessageWithPlan(template.Footer, info, webhook, template, now, mentionPlan{})); footer != "" {
		embed.Footer = &discordFooter{Text: footer}
	}
	return discordWebhookPayload{
		Username:        route.Username,
		AvatarURL:       route.AvatarURL,
		Embeds:          []discordEmbed{embed},
		AllowedMentions: &discordAllowedMentions{Parse: []string{}},
	}
}

func milestoneFailure() deliveryFailure {
	return deliveryFailure{
		Kind:      deliveryKindError,
		Level:     deliveryLevelError,
		RateKind:  deliveryKindSkipped,
		RateLevel: deliveryLevelInfo,
		Operation: "post the viewer milestone to",
		RateLabel: "by",
	}
}

func endedFailure(ended *EndedRecord) deliveryFailure {
	failure := deliveryFailure{
		Kind:      deliveryKindEdited,
		Level:     deliveryLevelError,
		Operation: "backfill the VOD link for",
		RateLabel: "updating the ended message in",
	}
	if ended != nil {
		failure.MessageID = ended.MessageID
	}
	return failure
}

func specificVODURL(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "http") && strings.Contains(value, "/videos/")
}

func endedStreamInfo(channel Channel, user *twitchUser, ended *EndedRecord, vodURL string) StreamInfo {
	var info StreamInfo
	if user != nil {
		info = streamInfoFromTwitch(user, false)
	}
	info.Login = formatutil.FirstNonEmpty(strings.TrimSpace(info.Login), channel.Login)
	info.Streamer = formatutil.FirstNonEmpty(strings.TrimSpace(info.Streamer), channel.DisplayName)
	if info.Streamer == "" {
		info.Streamer = channel.Login
	}
	if info.URL == "" {
		info.URL = "https://www.twitch.tv/" + channel.Login
	}
	info.DiscordID = channel.DiscordID
	info.Live = false
	info.VODURL = vodURL
	if ended != nil {
		info.StreamID = ended.StreamID
		info.Title = ended.Title
		info.Game = ended.Game
		info.StartedAt = parseTime(ended.StartedAt)
	}
	return info
}

func endedTemplateFor(route routeSettings) Template {
	if route.Cleanup.Template != nil {
		return *normalizeEndedTemplate(*route.Cleanup.Template)
	}
	return defaultEndedTemplate()
}

// endedRetryDue applies a light bounded backoff: the first few checks retry
// immediately so a VOD that appears right after a stream ends is picked up
// quickly, and later attempts space out.
func endedRetryDue(ended *EndedRecord, now time.Time) bool {
	if ended == nil || ended.Attempts < 3 {
		return true
	}
	last := parseTime(ended.LastAttemptAt)
	if last.IsZero() {
		return true
	}
	shift := ended.Attempts - 3
	if shift > 6 {
		shift = 6
	}
	delay := time.Duration(1<<shift) * time.Minute
	return !now.Before(last.Add(delay))
}

func (a *App) clearEndedRecord(channelID, webhookID string) {
	a.mutateDestination(channelID, webhookID, func(destination *Destination) bool {
		if destination.Ended == nil {
			return false
		}
		destination.Ended = nil
		return true
	})
}

// processEndedRecords retries pending ended-message work: expiring old ended
// messages and backfilling a VOD link once Twitch publishes it.
func (a *App) processEndedRecords(ctx context.Context, channel Channel, webhooks []Webhook, user *twitchUser, now time.Time) {
	vodURL := ""
	if user != nil {
		vodURL = latestVODURL(user, channel.Login)
	}
	for _, destination := range channel.Destinations {
		ended := destination.Ended
		if ended == nil {
			continue
		}
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil {
			a.clearEndedRecord(channel.ID, destination.WebhookID)
			continue
		}
		targetURL := formatutil.FirstNonEmpty(ended.WebhookURL, webhook.URL)
		if targetURL == "" {
			a.clearEndedRecord(channel.ID, destination.WebhookID)
			continue
		}
		if !webhook.Enabled || webhook.Invalid {
			continue
		}
		if destinationRateLimited(destination, time.Now()) {
			continue
		}
		if ended.ExpiresAt != "" {
			if expires, err := time.Parse(time.RFC3339, ended.ExpiresAt); err == nil && !expires.IsZero() && !now.Before(expires) {
				a.expireEndedRecord(ctx, channel, destination, *webhook, targetURL, now)
				continue
			}
		}
		if !ended.VODPending {
			continue
		}
		if ended.Attempts >= maxEndedAttempts {
			a.giveUpEndedVOD(channel.ID, destination.WebhookID, now)
			continue
		}
		if !endedRetryDue(ended, now) {
			continue
		}

		info := endedStreamInfo(channel, user, ended, vodURL)
		route := routeSettingsFor(destination, *webhook, ended.Game)
		if !specificVODURL(vodURL) {
			a.mutateDestination(channel.ID, destination.WebhookID, func(d *Destination) bool {
				if d.Ended == nil {
					return false
				}
				d.Ended.Attempts++
				d.Ended.LastAttemptAt = now.UTC().Format(time.RFC3339)
				if d.Ended.Attempts >= maxEndedAttempts {
					d.Ended.VODPending = false
					if d.Ended.ExpiresAt == "" {
						d.Ended = nil
					}
				}
				return true
			})
			continue
		}

		messageID, edited, err := a.backfillEndedVOD(ctx, destination, *webhook, route, ended, info, targetURL, now)
		if err != nil {
			a.recordDiscordFailure(channel, *webhook, info, endedFailure(ended), err)
			if cleanupClearOnError(err) {
				a.clearEndedRecord(channel.ID, destination.WebhookID)
				continue
			}
			a.mutateDestination(channel.ID, destination.WebhookID, func(d *Destination) bool {
				if d.Ended == nil {
					return false
				}
				d.Ended.Attempts++
				d.Ended.LastAttemptAt = now.UTC().Format(time.RFC3339)
				if d.Ended.Attempts >= maxEndedAttempts {
					d.Ended.VODPending = false
					if d.Ended.ExpiresAt == "" {
						d.Ended = nil
					}
				}
				return true
			})
			continue
		}

		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		a.mutateDestination(channel.ID, destination.WebhookID, func(d *Destination) bool {
			if d.Ended == nil {
				return false
			}
			if messageID != "" {
				d.Ended.MessageID = messageID
			}
			d.Ended.VODPending = false
			d.Ended.LastAttemptAt = now.UTC().Format(time.RFC3339)
			if d.Ended.ExpiresAt == "" && route.Cleanup.ExpireAfterSeconds > 0 {
				endedAt := parseTime(d.Ended.EndedAt)
				if endedAt.IsZero() {
					endedAt = now
				}
				d.Ended.ExpiresAt = endedAt.Add(time.Duration(route.Cleanup.ExpireAfterSeconds) * time.Second).UTC().Format(time.RFC3339)
			}
			if d.Ended.Mode != cleanupEdit && d.Ended.Mode != cleanupPost {
				d.Ended = nil
			} else if d.Ended.MessageID == "" && d.Ended.ExpiresAt == "" {
				d.Ended = nil
			}
			return true
		})
		kind := deliveryKindEdited
		if !edited {
			kind = deliveryKindPosted
		}
		delivery := deliveryRecordFor(channel, *webhook, info)
		delivery.Kind = kind
		delivery.Level = deliveryLevelSuccess
		delivery.MessageID = messageID
		delivery.Reason = "VOD backfill"
		a.recordDelivery(delivery)
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("Added the VOD link to the ended message in %s.", webhook.Label))
	}
}

func (a *App) backfillEndedVOD(ctx context.Context, destination Destination, webhook Webhook, route routeSettings, ended *EndedRecord, info StreamInfo, targetURL string, now time.Time) (string, bool, error) {
	template := endedTemplateFor(route)
	payloadRoute := route
	payloadRoute.Template = template
	payload := buildPayloadForRoute(webhook, payloadRoute, info, now, false, mentionPlan{})
	payload.AllowedMentions = &discordAllowedMentions{Parse: []string{}}
	if payload.Username == "" {
		payload.Username = strings.TrimSpace(webhook.Username)
	}
	if payload.AvatarURL == "" {
		payload.AvatarURL = strings.TrimSpace(webhook.AvatarURL)
	}

	if ended.MessageID != "" {
		result, err := editDiscordContext(a.discordLimiter, ctx, targetURL, ended.MessageID, payload, ended.ThreadID)
		if err != nil {
			return "", true, err
		}
		messageID := result.MessageID
		if messageID == "" {
			messageID = ended.MessageID
		}
		return messageID, true, nil
	}
	if ended.Mode != cleanupPost {
		return "", false, errors.New("the ended message is no longer available to edit")
	}
	result, err := postDiscordContextWithOptions(a.discordLimiter, ctx, targetURL, payload, discordWebhookOptions{ThreadID: ended.ThreadID})
	if err != nil {
		return "", false, err
	}
	return result.MessageID, false, nil
}

func (a *App) giveUpEndedVOD(channelID, webhookID string, now time.Time) {
	a.mutateDestination(channelID, webhookID, func(destination *Destination) bool {
		if destination.Ended == nil || !destination.Ended.VODPending {
			return false
		}
		destination.Ended.VODPending = false
		destination.Ended.LastAttemptAt = now.UTC().Format(time.RFC3339)
		if destination.Ended.ExpiresAt == "" {
			destination.Ended = nil
		}
		return true
	})
}

func (a *App) expireEndedRecord(ctx context.Context, channel Channel, destination Destination, webhook Webhook, targetURL string, now time.Time) {
	ended := destination.Ended
	if ended == nil {
		return
	}
	info := endedStreamInfo(channel, nil, ended, "")
	if ended.MessageID != "" {
		if err := deleteDiscordContext(a.discordLimiter, ctx, targetURL, ended.MessageID, ended.ThreadID); err != nil {
			a.recordDiscordFailure(channel, webhook, info, cleanupFailure(ended.Mode, ended.MessageID), err)
			if cleanupClearOnError(err) {
				a.clearEndedRecord(channel.ID, webhook.ID)
				return
			}
			a.mutateDestination(channel.ID, webhook.ID, func(d *Destination) bool {
				if d.Ended == nil {
					return false
				}
				d.Ended.Attempts++
				d.Ended.LastAttemptAt = now.UTC().Format(time.RFC3339)
				if d.Ended.Attempts >= maxEndedAttempts {
					d.Ended = nil
				}
				return true
			})
			return
		}
		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		delivery := deliveryRecordFor(channel, webhook, info)
		delivery.Kind = deliveryKindCleaned
		delivery.Level = deliveryLevelSuccess
		delivery.MessageID = ended.MessageID
		delivery.Reason = "expired the ended message"
		a.recordDelivery(delivery)
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Removed the expired ended message in %s.", webhook.Label))
	}
	a.clearEndedRecord(channel.ID, webhook.ID)
}

// recordEndedCleanup stores follow-up work for a stream-end message: an
// expiry timer and/or a pending VOD backfill, depending on settings.
func (a *App) recordEndedCleanup(channel Channel, destination Destination, webhook Webhook, cleanup CleanupSettings, record *LiveMessage, info StreamInfo, messageID, targetURL, threadID string, now time.Time) {
	if cleanup.Mode != cleanupEdit && cleanup.Mode != cleanupPost {
		return
	}
	template := defaultEndedTemplate()
	if cleanup.Template != nil {
		template = *normalizeEndedTemplate(*cleanup.Template)
	}
	pending := cleanup.BackfillVOD && templateUsesPlaceholder(template, "vod") && strings.TrimSpace(info.VODURL) == ""
	expiresAt := ""
	if cleanup.ExpireAfterSeconds > 0 {
		expiresAt = now.Add(time.Duration(cleanup.ExpireAfterSeconds) * time.Second).UTC().Format(time.RFC3339)
	}
	if !pending && expiresAt == "" {
		return
	}
	ended := &EndedRecord{
		MessageID:     strings.TrimSpace(messageID),
		WebhookURL:    strings.TrimSpace(targetURL),
		ThreadID:      strings.TrimSpace(threadID),
		StreamID:      strings.TrimSpace(info.StreamID),
		Title:         strings.TrimSpace(info.Title),
		Game:          strings.TrimSpace(info.Game),
		StartedAt:     formatOptionalTime(info.StartedAt),
		EndedAt:       now.UTC().Format(time.RFC3339),
		ExpiresAt:     expiresAt,
		Mode:          cleanup.Mode,
		VODPending:    pending,
		Attempts:      0,
		LastAttemptAt: now.UTC().Format(time.RFC3339),
	}
	if record != nil {
		if ended.StreamID == "" {
			ended.StreamID = strings.TrimSpace(record.StreamID)
		}
		if ended.Title == "" {
			ended.Title = strings.TrimSpace(record.Title)
		}
		if ended.Game == "" {
			ended.Game = strings.TrimSpace(record.Game)
		}
		if ended.StartedAt == "" {
			ended.StartedAt = strings.TrimSpace(record.StartedAt)
		}
	}
	if ended.MessageID == "" && ended.ExpiresAt == "" {
		// Nothing to edit later and nothing to expire; a post-mode follow-up
		// can still be tracked only when it has a message ID.
		return
	}
	if ended.MessageID == "" && !pending {
		return
	}
	a.mutateDestination(channel.ID, webhook.ID, func(d *Destination) bool {
		d.Ended = ended
		return true
	})
}
