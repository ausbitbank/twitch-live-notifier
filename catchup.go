package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	catchUpMissedWindow = 12 * time.Hour
	catchUpClockSkew    = 5 * time.Minute
)

// runCatchUpScan checks enabled channels for a recent broadcast that was not
// seen by the notifier. It is safe to call from tests or the monitor loop.
func (a *App) runCatchUpScan(ctx context.Context) error {
	a.catchUpMu.Lock()
	defer a.catchUpMu.Unlock()
	return a.runCatchUpScanLocked(ctx)
}

// maybeRunCatchUpScan runs the startup catch-up scan once the first check
// cycle succeeds, and again when catch-up is enabled while the app is running.
// The caller is the monitor goroutine.
func (a *App) maybeRunCatchUpScan(ctx context.Context) {
	a.catchUpMu.Lock()
	defer a.catchUpMu.Unlock()

	if a.IsPaused() {
		return
	}
	a.mu.RLock()
	mode := normalizeCatchUpMissed(a.cfg.Settings.CatchUpMissed)
	lastCheck := a.lastCheck
	lastCheckError := a.lastCheckError
	summary := a.lastCheckSummary
	a.mu.RUnlock()

	if mode == "" {
		a.catchUpModeSeen = ""
		return
	}
	if a.catchUpModeSeen == mode {
		return
	}

	if !a.catchUpStarted {
		// Startup scans wait for the first check cycle to finish successfully
		// so live channels and statuses are settled before looking for gaps.
		if lastCheck.IsZero() || a.isChecking() || lastCheckError != "" || summary.Errors > 0 {
			return
		}
		a.catchUpStarted = true
	} else if a.isChecking() {
		return
	}

	a.catchUpModeSeen = mode
	_ = a.runCatchUpScanLocked(ctx)
}

func (a *App) runCatchUpScanLocked(ctx context.Context) error {
	if a.IsPaused() {
		return nil
	}
	cfg := a.ConfigSnapshot()
	mode := normalizeCatchUpMissed(cfg.Settings.CatchUpMissed)
	if mode != "note" && mode != "post" {
		return nil
	}

	now := time.Now()
	for _, channel := range cfg.Channels {
		if !channel.Enabled {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if a.IsPaused() {
			return nil
		}
		if a.statusFor(channel.ID).Live {
			continue
		}

		user, err := a.fetchCatchUpChannel(ctx, channel.Login)
		if err != nil {
			if ctx.Err() == nil {
				a.addActivity(deliveryLevelError, fmt.Sprintf("Could not check missed streams for %s: %v", catchUpChannelName(channel), err))
			}
			continue
		}
		if user == nil || user.Stream != nil {
			// The channel is live now; live alerts own this stream.
			continue
		}
		broadcast := user.LastBroadcast
		if broadcast == nil {
			continue
		}
		broadcastID := strings.TrimSpace(broadcast.ID)
		if broadcastID == "" || catchUpBroadcastSeen(channel, broadcastID) {
			continue
		}
		started, err := time.Parse(time.RFC3339, strings.TrimSpace(broadcast.StartedAt))
		if err != nil || started.IsZero() {
			continue
		}
		if started.After(now.Add(catchUpClockSkew)) || now.Sub(started) > catchUpMissedWindow {
			continue
		}

		info := catchUpStreamInfo(channel, user, broadcastID, started)
		switch mode {
		case "note":
			a.recordCatchUpNote(channel, info)
		case "post":
			a.postCatchUp(ctx, channel, cfg.Webhooks, info, now)
		}
		if err := a.markCatchUpSeen(channel.ID, broadcastID); err != nil {
			a.addActivity(deliveryLevelError, fmt.Sprintf("Could not save catch-up state for %s: %v", catchUpChannelName(channel), err))
		}
	}
	return nil
}

func (a *App) fetchCatchUpChannel(ctx context.Context, login string) (*twitchUser, error) {
	if a.catchUpFetcher != nil {
		return a.catchUpFetcher(ctx, login)
	}
	return fetchTwitchChannel(ctx, login)
}

func catchUpChannelName(channel Channel) string {
	if name := strings.TrimSpace(channel.DisplayName); name != "" {
		return name
	}
	return channel.Login
}

func catchUpBroadcastSeen(channel Channel, broadcastID string) bool {
	if broadcastID == "" {
		return true
	}
	if broadcastID == strings.TrimSpace(channel.LastSeenBroadcastID) || broadcastID == strings.TrimSpace(channel.LastAlertStreamID) {
		return true
	}
	for _, destination := range channel.Destinations {
		if broadcastID == strings.TrimSpace(destination.LastStreamID) {
			return true
		}
	}
	return false
}

func catchUpStreamInfo(channel Channel, user *twitchUser, broadcastID string, started time.Time) StreamInfo {
	info := streamInfoFromTwitch(user, false)
	login := strings.ToLower(strings.TrimSpace(user.Login))
	if login == "" {
		login = strings.ToLower(strings.TrimSpace(channel.Login))
	}
	fallbackName := strings.TrimSpace(channel.DisplayName)
	if fallbackName == "" {
		fallbackName = channel.Login
	}
	info.StreamID = broadcastID
	info.Login = login
	info.Streamer = displayNameFor(user, fallbackName)
	info.URL = channelURLFor(user, channel.Login)
	info.VODURL = latestVODURL(user, login)
	info.AvatarURL = user.ProfileImageURL
	info.DiscordID = channel.DiscordID
	info.StartedAt = started
	info.Live = false
	return info
}

func (a *App) recordCatchUpNote(channel Channel, info StreamInfo) {
	record := deliveryRecordFor(channel, Webhook{}, info)
	record.Kind = deliveryKindCatchUp
	record.Level = deliveryLevelInfo
	record.Reason = "missed stream while offline: " + info.Title
	a.recordDelivery(record)
	a.addActivity(deliveryLevelInfo, fmt.Sprintf("Missed stream from %s while offline: %s.", info.Streamer, info.Title))
}

func (a *App) postCatchUp(ctx context.Context, channel Channel, webhooks []Webhook, info StreamInfo, now time.Time) {
	if allowed, reason := catchUpFiltersAllow(channel.Filters, info, now); !allowed {
		record := deliveryRecordFor(channel, Webhook{}, info)
		record.Kind = deliveryKindCatchUp
		record.Level = deliveryLevelInfo
		record.Reason = "channel filter: " + reason
		a.recordDelivery(record)
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Skipped catch-up message for %s: %s.", info.Streamer, reason))
		return
	}

	for _, destination := range channel.Destinations {
		if err := ctx.Err(); err != nil {
			return
		}
		webhook := findWebhook(webhooks, destination.WebhookID)
		if webhook == nil || !webhook.Enabled || webhook.Invalid {
			continue
		}
		if destination.Filters != nil {
			if allowed, reason := catchUpFiltersAllow(*destination.Filters, info, now); !allowed {
				record := deliveryRecordFor(channel, *webhook, info)
				record.Kind = deliveryKindCatchUp
				record.Level = deliveryLevelInfo
				record.Reason = "route filter: " + reason
				a.recordDelivery(record)
				continue
			}
		}
		if destinationRateLimited(destination, now) {
			continue
		}

		route := routeSettingsFor(destination, *webhook, info.Game)
		route.Template = catchUpTemplateFor(route, info)
		payload := buildPayloadForRoute(*webhook, route, info, now, false, mentionPlan{})
		payload.AllowedMentions = &discordAllowedMentions{Parse: []string{}}

		options := discordWebhookOptions{ThreadID: route.ThreadID}
		result, postErr := postDiscordContextWithOptions(a.discordLimiter, ctx, webhook.URL, payload, options)
		if postErr != nil {
			failure := deliveryFailure{
				Kind:      deliveryKindCatchUp,
				Level:     deliveryLevelError,
				RateKind:  deliveryKindCatchUp,
				RateLevel: deliveryLevelInfo,
				Operation: "send a catch-up message to",
				RateLabel: "sending a catch-up message to",
			}
			a.recordDiscordFailure(channel, *webhook, info, failure, postErr)
			continue
		}

		a.clearDestinationRateLimit(channel.ID, webhook.ID)
		a.recordWebhookSuccess(webhook.ID)
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("Posted a catch-up message for %s to %s.", info.Streamer, webhook.Label))
		record := deliveryRecordFor(channel, *webhook, info)
		record.Kind = deliveryKindCatchUp
		record.Level = deliveryLevelSuccess
		record.MessageID = result.MessageID
		record.MessageURL = result.MessageURL()
		record.Reason = "missed stream while offline: " + info.Title
		a.recordDelivery(record)
	}
}

// catchUpTemplateFor keeps the destination's resolved template branding while
// turning the card into an explicit recap that never pings anyone.
func catchUpTemplateFor(route routeSettings, info StreamInfo) Template {
	base := normalizeTemplate(route.Template)
	pingOff := false
	template := base
	template.Content = "📼 **{streamer}** went live while the notifier was offline: **{title}**"
	template.EmbedTitle = "📼 Missed stream: {title}"
	template.EmbedDescription = "{streamer} went live on {game|Twitch} while the notifier was offline."
	template.ShowImage = false
	template.ShowGame = true
	template.ShowViewers = false
	template.ShowLiveSince = true
	template.PingStreamer = &pingOff
	template.PingRoles = &pingOff
	template.AllowEveryone = false
	template.FieldOrder = nil

	fields := cloneTemplateFields(base.CustomFields)
	if len(fields) >= maxCustomFields {
		fields = fields[:maxCustomFields-1]
	}
	vodValue := "No VOD available"
	if strings.TrimSpace(info.VODURL) != "" {
		vodValue = fmt.Sprintf("[Watch the VOD](%s)", info.VODURL)
	}
	template.CustomFields = append(fields, TemplateField{Name: "VOD", Value: vodValue, Inline: false})
	return template
}

// catchUpFiltersAllow applies the game, title, and allowed-day rules that make
// sense for an already-ended stream. Timing rules (delay, quiet hours,
// cooldown, first-of-day, minimum viewers) do not apply to a recap.
func catchUpFiltersAllow(raw StreamFilters, info StreamInfo, now time.Time) (bool, string) {
	filters := normalizeStreamFilters(raw)
	localNow := now.In(time.Local)
	if len(filters.AllowedDays) > 0 && !containsInt(filters.AllowedDays, int(localNow.Weekday())) {
		return false, "today is not an allowed day"
	}

	game := strings.TrimSpace(info.Game)
	title := strings.TrimSpace(info.Title)
	if rule, ok := matchRule(game, filters.ExcludeGames); ok {
		return false, fmt.Sprintf("excluded game/category %q", rule)
	}
	if len(filters.IncludeGames) > 0 {
		if _, ok := matchRule(game, filters.IncludeGames); !ok {
			return false, "game/category is not in the include list"
		}
	}
	if rule, ok := matchRule(title, filters.ExcludeTitles); ok {
		return false, fmt.Sprintf("title contains excluded keyword %q", rule)
	}
	if len(filters.IncludeTitles) > 0 {
		if _, ok := matchRule(title, filters.IncludeTitles); !ok {
			return false, "title does not contain an included keyword"
		}
	}
	return true, ""
}

func (a *App) markCatchUpSeen(channelID, broadcastID string) error {
	return a.mutateConfig(func(cfg *Config) error {
		index := channelIndexIn(cfg, channelID)
		if index < 0 {
			return nil
		}
		cfg.Channels[index].LastSeenBroadcastID = broadcastID
		return nil
	})
}
