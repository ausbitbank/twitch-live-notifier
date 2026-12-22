package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// testWebhookContext posts a test message using the destination's saved URL,
// identity, and thread target.
func (a *App) testWebhookContext(ctx context.Context, id string) (discordPostResult, error) {
	a.mu.RLock()
	index := a.webhookIndexLocked(id)
	if index < 0 {
		a.mu.RUnlock()
		return discordPostResult{}, errDestinationNotFound
	}
	webhook := a.cfg.Webhooks[index]
	a.mu.RUnlock()

	now := time.Now()
	info := sampleStreamInfo()
	route := routeSettingsFor(Destination{}, webhook, info.Game)
	payload := buildTestWebhookPayload(now)
	payload.Username = route.Username
	payload.AvatarURL = route.AvatarURL
	result, err := postDiscordContextWithOptions(a.discordLimiter, ctx, webhook.URL, payload, threadPostOptions(route, webhook, info, now))
	if err != nil {
		a.recordWebhookFailure(webhook.ID, err)
		a.addActivity(deliveryLevelError, fmt.Sprintf("Webhook test for %s failed: %v", webhook.Label, err))
		a.recordDelivery(DeliveryRecord{
			Kind:         deliveryKindError,
			Level:        deliveryLevelError,
			WebhookID:    webhook.ID,
			WebhookLabel: webhook.Label,
			Reason:       "test webhook: " + err.Error(),
		})
		return discordPostResult{}, err
	}
	a.recordWebhookSuccess(webhook.ID)
	a.addActivity(deliveryLevelSuccess, "Sent a test message to "+webhook.Label+".")
	a.recordDelivery(DeliveryRecord{
		Kind:         deliveryKindPosted,
		Level:        deliveryLevelSuccess,
		WebhookID:    webhook.ID,
		WebhookLabel: webhook.Label,
		MessageID:    result.MessageID,
		MessageURL:   result.MessageURL(),
		Reason:       "test webhook",
	})
	return result, nil
}

// testWebhookDraftContext posts a test using the values currently in the
// destination editor. It validates the same URL, identity, and thread rules as
// a saved destination but does not need the destination to exist yet.
func (a *App) testWebhookDraftContext(ctx context.Context, rawURL, username, avatarURL, threadID string) (discordPostResult, error) {
	webhookURL, err := normalizeWebhookURL(rawURL)
	if err != nil {
		return discordPostResult{}, err
	}
	name, avatar, err := normalizeWebhookIdentity(username, avatarURL)
	if err != nil {
		return discordPostResult{}, err
	}
	thread, err := normalizeThreadID(threadID)
	if err != nil {
		return discordPostResult{}, err
	}
	payload := buildTestWebhookPayload(time.Now())
	payload.Username = name
	payload.AvatarURL = avatar
	return postDiscordContextWithOptions(a.discordLimiter, ctx, webhookURL, payload, discordWebhookOptions{ThreadID: thread})
}

// sendSampleContext posts a clearly marked last-stream sample to the selected
// destinations. The context bounds the Twitch lookup and Discord posts.
func (a *App) sendSampleContext(ctx context.Context, channelID string, webhookIDs []string) (int, error) {
	a.mu.RLock()
	channelIndex := a.channelIndexLocked(channelID)
	if channelIndex < 0 {
		a.mu.RUnlock()
		return 0, errChannelNotFound
	}
	channel := a.cfg.Channels[channelIndex]
	allWebhooks := append([]Webhook(nil), a.cfg.Webhooks...)
	a.mu.RUnlock()

	if len(webhookIDs) == 0 {
		for _, destination := range channel.Destinations {
			webhookIDs = append(webhookIDs, destination.WebhookID)
		}
	}
	if len(webhookIDs) == 0 {
		return 0, errors.New("choose at least one destination")
	}

	user, err := fetchTwitchChannel(ctx, channel.Login)
	if err != nil {
		return 0, err
	}
	if user.LastBroadcast == nil {
		return 0, errors.New("this streamer has no previous stream to use as a sample")
	}
	info := streamInfoFromTwitch(user, false)
	info.DiscordID = channel.DiscordID
	now := time.Now()
	count := 0
	for _, webhookID := range webhookIDs {
		webhook := findWebhook(allWebhooks, webhookID)
		if webhook == nil {
			continue
		}
		var destination *Destination
		for i := range channel.Destinations {
			if channel.Destinations[i].WebhookID == webhookID {
				destination = &channel.Destinations[i]
				break
			}
		}
		destinationValue := Destination{WebhookID: webhookID}
		if destination != nil {
			destinationValue = *destination
		}
		route := routeSettingsFor(destinationValue, *webhook, info.Game)
		payload := buildPayloadForRoute(*webhook, route, info, now, true, mentionPlan{})
		payload.AllowedMentions = &discordAllowedMentions{Parse: []string{}}
		if _, err := postDiscordContextWithOptions(a.discordLimiter, ctx, webhook.URL, payload, threadPostOptions(route, *webhook, info, now)); err != nil {
			a.recordWebhookFailure(webhook.ID, err)
			a.addActivity(deliveryLevelError, fmt.Sprintf("Sample post to %s failed: %v", webhook.Label, err))
			record := deliveryRecordFor(channel, *webhook, info)
			record.Kind = deliveryKindError
			record.Level = deliveryLevelError
			record.Reason = "sample: " + err.Error()
			a.recordDelivery(record)
			continue
		}
		a.recordWebhookSuccess(webhook.ID)
		count++
		a.addActivity(deliveryLevelSuccess, "Sent a last-stream sample to "+webhook.Label+".")
		record := deliveryRecordFor(channel, *webhook, info)
		record.Kind = deliveryKindPosted
		record.Level = deliveryLevelSuccess
		record.Reason = "sample"
		a.recordDelivery(record)
	}
	if count == 0 {
		return 0, errors.New("the sample could not be posted")
	}
	return count, nil
}

func (a *App) Preview(template Template, channelID, webhookLabel string, roleIDs []string) (discordWebhookPayload, []string) {
	return a.PreviewWebhook(Webhook{
		Label:    webhookLabel,
		RoleIDs:  roleIDs,
		Template: template,
	}, channelID, false)
}

// PreviewWebhook renders a full destination-shaped webhook, including the
// custom identity, thread-aware button links, and route-level template.
func (a *App) PreviewWebhook(webhook Webhook, channelID string, ended bool) (discordWebhookPayload, []string) {
	if strings.TrimSpace(webhook.Label) == "" {
		webhook.Label = "Discord"
	}
	webhook.RoleIDs = sanitizeRoleIDs(webhook.RoleIDs)
	info := a.previewInfo(channelID)
	if ended {
		info.Live = false
		info.Viewers = 0
	}
	now := time.Now()
	route := routeSettingsFor(Destination{}, webhook, info.Game)
	plan := mentionPlanFor(webhook, route.Template, info, Channel{}, now)
	payload := buildPayloadForRoute(webhook, route, info, now, false, plan)
	payload.Issues = LintWebhook(webhook)
	template := route.Template
	unknown := append([]string{}, unknownPlaceholders(template.Content)...)
	unknown = append(unknown, unknownPlaceholders(template.EmbedTitle)...)
	unknown = append(unknown, unknownPlaceholders(template.EmbedDescription)...)
	unknown = append(unknown, unknownPlaceholders(template.Footer)...)
	for _, field := range template.CustomFields {
		unknown = append(unknown, unknownPlaceholders(field.Name)...)
		unknown = append(unknown, unknownPlaceholders(field.Value)...)
	}
	for _, button := range route.Buttons {
		unknown = append(unknown, unknownPlaceholders(button.Label)...)
		unknown = append(unknown, unknownPlaceholders(button.URL)...)
	}
	seen := map[string]bool{}
	var unique []string
	for _, token := range unknown {
		if !seen[token] {
			seen[token] = true
			unique = append(unique, token)
		}
	}
	return payload, unique
}

func (a *App) previewInfo(channelID string) StreamInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		return sampleStreamInfo()
	}
	channel := a.cfg.Channels[index]
	status := a.statuses[channelID]
	info := StreamInfo{
		Login:     channel.Login,
		Streamer:  channel.DisplayName,
		URL:       "https://www.twitch.tv/" + channel.Login,
		AvatarURL: channel.AvatarURL,
		DiscordID: channel.DiscordID,
		Live:      status.Live,
	}
	switch {
	case status.Live:
		info.Title = status.Title
		info.Game = status.Game
		info.Thumbnail = status.Thumbnail
		info.Viewers = status.Viewers
		info.StartedAt = parseTime(status.StartedAt)
	case status.LastTitle != "":
		info.Title = status.LastTitle
		info.Game = status.LastGame
		info.Thumbnail = status.LastThumbnail
		info.StartedAt = parseTime(status.LastStartedAt)
	default:
		info.Title = "Your next stream"
		info.Game = "Just Chatting"
		info.Thumbnail = channel.BannerURL
		info.StartedAt = time.Now().Add(-2 * time.Hour)
		info.Viewers = 0
	}
	return info
}

func parseTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}
