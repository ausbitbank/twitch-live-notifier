package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const twitchScheduleQuery = `query StreamSchedule($login: String!) {
  user(login: $login) {
    schedule {
      segments {
        id
        title
        startAt
        endAt
        cancelAt
        isCancelled
        categories {
          id
          name
        }
        game {
          id
          name
        }
      }
    }
  }
}`

type twitchScheduleSegment struct {
	ID      string
	Title   string
	Game    string
	StartAt time.Time
}

type twitchScheduleSegmentJSON struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	StartAt     string       `json:"startAt"`
	EndAt       string       `json:"endAt"`
	CancelAt    string       `json:"cancelAt"`
	IsCancelled bool         `json:"isCancelled"`
	Categories  []twitchGame `json:"categories"`
	Game        *twitchGame  `json:"game"`
}

type twitchScheduleResponse struct {
	Data struct {
		User *struct {
			Schedule *struct {
				Segments []twitchScheduleSegmentJSON `json:"segments"`
			} `json:"schedule"`
		} `json:"user"`
	} `json:"data"`
	Errors []twitchGQLError `json:"errors"`
}

func fetchTwitchSchedule(ctx context.Context, login string) (*twitchScheduleSegment, error) {
	return fetchTwitchScheduleAt(ctx, login, time.Now())
}

func fetchTwitchScheduleAt(ctx context.Context, login string, now time.Time) (*twitchScheduleSegment, error) {
	login, err := normalizeTwitchLogin(login)
	if err != nil {
		return nil, err
	}
	body, err := newTwitchGQLBody(twitchScheduleQuery, map[string]string{"login": login})
	if err != nil {
		return nil, err
	}
	var segment *twitchScheduleSegment
	_, err = retryTwitch(ctx, func() (time.Duration, bool, error) {
		var retryAfter time.Duration
		var retryable bool
		var attemptErr error
		segment, retryAfter, retryable, attemptErr = fetchTwitchScheduleAttempt(ctx, login, body, now)
		return retryAfter, retryable, attemptErr
	})
	if err != nil {
		return nil, err
	}
	return segment, nil
}

func fetchTwitchScheduleAttempt(ctx context.Context, login string, body []byte, now time.Time) (*twitchScheduleSegment, time.Duration, bool, error) {
	responseBody, retryAfter, retryable, err := postTwitchGQL(ctx, body, "https://www.twitch.tv/"+login+"/schedule")
	if err != nil {
		return nil, retryAfter, retryable, err
	}
	var response twitchScheduleResponse
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return nil, 0, false, fmt.Errorf("Twitch returned an invalid schedule response: %w", err)
	}
	if err := twitchErrorMessage(response.Errors); err != nil {
		return nil, 0, false, err
	}
	if response.Data.User == nil {
		return nil, 0, false, errTwitchChannelNotFound
	}
	if response.Data.User.Schedule == nil {
		return nil, 0, false, nil
	}
	var upcoming *twitchScheduleSegment
	for _, raw := range response.Data.User.Schedule.Segments {
		id := strings.TrimSpace(raw.ID)
		if id == "" || raw.IsCancelled || strings.TrimSpace(raw.CancelAt) != "" {
			continue
		}
		startAt, err := time.Parse(time.RFC3339, strings.TrimSpace(raw.StartAt))
		if err != nil || !startAt.After(now) {
			continue
		}
		game := ""
		if len(raw.Categories) > 0 {
			game = strings.TrimSpace(raw.Categories[0].Name)
		}
		if game == "" && raw.Game != nil {
			game = strings.TrimSpace(raw.Game.Name)
		}
		candidate := &twitchScheduleSegment{
			ID:      id,
			Title:   strings.TrimSpace(raw.Title),
			Game:    game,
			StartAt: startAt,
		}
		if upcoming == nil || candidate.StartAt.Before(upcoming.StartAt) {
			upcoming = candidate
		}
	}
	return upcoming, 0, false, nil
}

func (a *App) fetchScheduleSegment(ctx context.Context, login string, now time.Time) (*twitchScheduleSegment, error) {
	if a.scheduleFetcher != nil {
		return a.scheduleFetcher(ctx, login, now)
	}
	return fetchTwitchScheduleAt(ctx, login, now)
}

func (a *App) processScheduleReminders(ctx context.Context, channel Channel, webhooks []Webhook, now time.Time) int {
	if !channel.Enabled || a.IsPaused() {
		return 0
	}
	hasReminder := false
	for _, destination := range channel.Destinations {
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil || !webhook.Enabled || webhook.Invalid {
			continue
		}
		if normalizeReminderMinutes(webhook.ReminderMinutes) > 0 {
			hasReminder = true
			break
		}
	}
	if !hasReminder {
		return 0
	}

	segment, err := a.fetchScheduleSegment(ctx, channel.Login, now)
	if err != nil {
		if ctx.Err() == nil {
			a.addActivity(deliveryLevelError, fmt.Sprintf("Could not check the Twitch schedule for %s: %v", channelReminderName(channel), err))
		}
		return 0
	}
	if segment == nil || strings.TrimSpace(segment.ID) == "" || segment.StartAt.IsZero() {
		return 0
	}
	remaining := segment.StartAt.Sub(now)
	if remaining <= 0 {
		return 0
	}

	info := StreamInfo{
		StreamID:       segment.ID,
		Login:          channel.Login,
		Streamer:       channelReminderName(channel),
		Title:          segment.Title,
		Game:           segment.Game,
		URL:            "https://www.twitch.tv/" + channel.Login,
		AvatarURL:      channel.AvatarURL,
		DiscordID:      channel.DiscordID,
		ScheduledStart: segment.StartAt,
		Live:           false,
	}

	sentTo := make(map[string]bool)
	count := 0
	for _, destination := range channel.Destinations {
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil || !webhook.Enabled || webhook.Invalid || sentTo[webhook.ID] {
			continue
		}
		minutes := normalizeReminderMinutes(webhook.ReminderMinutes)
		if minutes <= 0 {
			continue
		}
		if stringSliceContains(webhook.RemindedSegments, segment.ID) {
			continue
		}
		if remaining > time.Duration(minutes)*time.Minute {
			continue
		}
		if !reminderFiltersAllow(normalizeStreamFilters(channel.Filters), info, now, time.Local) {
			continue
		}
		if destination.Filters != nil && !reminderFiltersAllow(normalizeStreamFilters(*destination.Filters), info, now, time.Local) {
			continue
		}

		template := defaultReminderTemplate()
		if webhook.ReminderTemplate != nil {
			template = *webhook.ReminderTemplate
		}
		deliveryWebhook := *webhook
		if strings.TrimSpace(destination.Username) != "" {
			deliveryWebhook.Username = destination.Username
		}
		if strings.TrimSpace(destination.AvatarURL) != "" {
			deliveryWebhook.AvatarURL = destination.AvatarURL
		}
		if len(destination.Buttons) > 0 {
			deliveryWebhook.Buttons = destination.Buttons
		}
		threadID := webhook.ThreadID
		if strings.TrimSpace(destination.ThreadID) != "" {
			threadID = destination.ThreadID
		}

		payload := buildPayloadWithTemplate(deliveryWebhook, template, info, now, false)
		result, postErr := postDiscordContextWithOptions(a.discordLimiter, ctx, webhook.URL, payload, discordWebhookOptions{ThreadID: threadID})
		if postErr != nil {
			failure := deliveryFailure{
				Kind:      deliveryKindReminder,
				Level:     deliveryLevelError,
				RateKind:  deliveryKindReminder,
				RateLevel: deliveryLevelInfo,
				Operation: "send a reminder to",
				RateLabel: "sending a reminder to",
			}
			a.recordDiscordFailure(channel, *webhook, info, failure, postErr)
			continue
		}

		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("Sent a going-live-soon reminder for %s to %s.", info.Streamer, webhook.Label))
		record := deliveryRecordFor(channel, deliveryWebhook, info)
		record.Kind = deliveryKindReminder
		record.Level = deliveryLevelSuccess
		record.MessageID = result.MessageID
		record.MessageURL = result.MessageURL()
		a.recordDelivery(record)
		if err := a.markReminderSent(webhook.ID, segment.ID); err != nil {
			a.addActivity(deliveryLevelError, "Could not save reminder state: "+err.Error())
		}
		sentTo[webhook.ID] = true
		count++
	}
	return count
}

func (a *App) markReminderSent(webhookID, segmentID string) error {
	return a.mutateConfig(func(cfg *Config) error {
		index := webhookIndexIn(cfg, webhookID)
		if index < 0 {
			return nil
		}
		segments := append(append([]string(nil), cfg.Webhooks[index].RemindedSegments...), segmentID)
		cfg.Webhooks[index].RemindedSegments = normalizeRemindedSegments(segments)
		return nil
	})
}

func channelReminderName(channel Channel) string {
	name := strings.TrimSpace(channel.DisplayName)
	if name == "" {
		return channel.Login
	}
	return name
}

func stringSliceContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func reminderFiltersAllow(filters StreamFilters, info StreamInfo, now time.Time, loc *time.Location) bool {
	if loc == nil {
		loc = time.Local
	}
	localNow := now.In(loc)
	if len(filters.AllowedDays) > 0 && !containsInt(filters.AllowedDays, int(localNow.Weekday())) {
		return false
	}
	if quietHoursReason(localNow, filters) != "" {
		return false
	}
	if filters.MinViewers > 0 && info.Viewers < filters.MinViewers {
		return false
	}
	game := strings.TrimSpace(info.Game)
	title := strings.TrimSpace(info.Title)
	if _, excluded := matchRule(game, filters.ExcludeGames); excluded {
		return false
	}
	if len(filters.IncludeGames) > 0 {
		if _, included := matchRule(game, filters.IncludeGames); !included {
			return false
		}
	}
	if _, excluded := matchRule(title, filters.ExcludeTitles); excluded {
		return false
	}
	if len(filters.IncludeTitles) > 0 {
		if _, included := matchRule(title, filters.IncludeTitles); !included {
			return false
		}
	}
	return true
}
