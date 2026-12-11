package main

import (
	"strings"
	"time"
)

func defaultTemplate() Template {
	pingStreamer := true
	pingRoles := true
	return Template{
		Content:          "🔴 **{streamer}** is live on Twitch!",
		EmbedTitle:       "{title}",
		EmbedDescription: "**{streamer}** is live now — come hang out!",
		Footer:           appName,
		Color:            "#9146FF",
		ShowAuthor:       true,
		ShowImage:        true,
		ShowGame:         true,
		ShowViewers:      true,
		ShowLiveSince:    true,
		PingStreamer:     &pingStreamer,
		PingRoles:        &pingRoles,
	}
}

func defaultEndedTemplate() Template {
	pingStreamer := false
	pingRoles := false
	return Template{
		Content:          "📴 **{streamer}**'s stream has ended.",
		EmbedTitle:       "{title}",
		EmbedDescription: "Thanks for watching! Last playing **{game}**.\n\n{vod}",
		Footer:           appName,
		Color:            "#2C2F33",
		ShowAuthor:       true,
		ShowImage:        false,
		ShowGame:         false,
		ShowViewers:      false,
		ShowLiveSince:    true,
		PingStreamer:     &pingStreamer,
		PingRoles:        &pingRoles,
	}
}

func normalizeCleanupSettings(cleanup CleanupSettings) CleanupSettings {
	cleanup.Mode = CleanupMode(strings.ToLower(strings.TrimSpace(string(cleanup.Mode))))
	switch cleanup.Mode {
	case cleanupDelete, cleanupEdit, cleanupPost:
	case cleanupOff, cleanupLegacyOff, cleanupLegacyNone:
		cleanup.Mode = cleanupOff
	default:
		cleanup.Mode = cleanupOff
	}
	if cleanup.Mode == cleanupEdit || cleanup.Mode == cleanupPost {
		if cleanup.Template == nil {
			template := defaultEndedTemplate()
			cleanup.Template = &template
		} else {
			cleanup.Template = normalizeEndedTemplate(*cleanup.Template)
		}
	} else {
		cleanup.Template = nil
	}
	return cleanup
}

// normalizeEndedTemplate keeps the same limits as a live template but defaults
// pings to off so closing a stream never pings a whole community by accident.
func normalizeEndedTemplate(t Template) *Template {
	if templateIsEmpty(t) {
		t = defaultEndedTemplate()
		return &t
	}
	// normalizeTemplate applies the shared field limits; remember which values
	// were absent so the ended-specific defaults can replace the live defaults.
	hadColor := strings.TrimSpace(t.Color) != ""
	hadPingStreamer := t.PingStreamer != nil
	hadPingRoles := t.PingRoles != nil
	t = normalizeTemplate(t)
	if !hadColor {
		t.Color = "#2C2F33"
	}
	if !hadPingStreamer {
		value := false
		t.PingStreamer = &value
	}
	if !hadPingRoles {
		value := false
		t.PingRoles = &value
	}
	t.AllowEveryone = false
	return &t
}

func normalizeUpdateSeconds(seconds int) int {
	if seconds <= 0 {
		return 0
	}
	if seconds < minLiveUpdateSeconds {
		return minLiveUpdateSeconds
	}
	if seconds > maxLiveUpdateSeconds {
		return maxLiveUpdateSeconds
	}
	return seconds
}

// normalizeRetryUntil clears malformed or already-expired retry timestamps.
func normalizeRetryUntil(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil || !parsed.After(time.Now()) {
		return ""
	}
	return value
}

// normalizeLiveMessage drops a record that cannot possibly be managed. Other
// fields are retained so cleanup can still use the original title/game when
// Twitch has already moved on to another broadcast.
func normalizeLiveMessage(message *LiveMessage) *LiveMessage {
	if message == nil {
		return nil
	}
	message.MessageID = strings.TrimSpace(message.MessageID)
	if message.MessageID == "" {
		return nil
	}
	message.WebhookURL = strings.TrimSpace(message.WebhookURL)
	message.ThreadID = strings.TrimSpace(message.ThreadID)
	message.StreamID = strings.TrimSpace(message.StreamID)
	message.Title = strings.TrimSpace(message.Title)
	message.Game = strings.TrimSpace(message.Game)
	message.VODURL = strings.TrimSpace(message.VODURL)
	message.StartedAt = strings.TrimSpace(message.StartedAt)
	message.PostedAt = strings.TrimSpace(message.PostedAt)
	message.LastEditedAt = strings.TrimSpace(message.LastEditedAt)
	return message
}

func cloneLiveMessage(message *LiveMessage) *LiveMessage {
	if message == nil {
		return nil
	}
	clone := *message
	return &clone
}

func cloneCleanupSettings(cleanup CleanupSettings) CleanupSettings {
	clone := cleanup
	if cleanup.Template != nil {
		template := cloneTemplate(*cleanup.Template)
		clone.Template = &template
	}
	return clone
}

func defaultSettings() Settings {
	return Settings{
		PollSeconds: 120,
		Theme:       "dark",
	}
}

func defaultConfig() Config {
	return Config{
		Version:  configVersion,
		Channels: []Channel{},
		Webhooks: []Webhook{},
		Settings: defaultSettings(),
	}
}

// normalizePollSeconds keeps the poll interval inside the supported range.
// Zero means "use the default"; other values clamp to the safe bounds.
func normalizePollSeconds(seconds int) int {
	switch {
	case seconds == 0:
		return 120
	case seconds < 30:
		return 30
	case seconds > 3600:
		return 3600
	default:
		return seconds
	}
}

// normalizeTheme maps unknown dashboard themes to the default.
func normalizeTheme(theme Theme) Theme {
	switch theme {
	case themeLight, themeSystem:
		return theme
	default:
		return themeDark
	}
}

func normalizeConfig(cfg *Config) {
	if cfg.Version < configVersion {
		cfg.Version = configVersion
	}
	if cfg.Channels == nil {
		cfg.Channels = []Channel{}
	}
	if cfg.Webhooks == nil {
		cfg.Webhooks = []Webhook{}
	}

	settings := cfg.Settings
	settings.PollSeconds = normalizePollSeconds(settings.PollSeconds)
	settings.Theme = normalizeTheme(settings.Theme)
	cfg.Settings = settings

	webhookIDs := make(map[string]bool, len(cfg.Webhooks))
	for i := range cfg.Webhooks {
		webhook := &cfg.Webhooks[i]
		if webhook.ID == "" {
			webhook.ID = newID()
		}
		webhookIDs[webhook.ID] = true
		if webhook.Label == "" {
			webhook.Label = "Discord"
		}
		webhook.RoleIDs = sanitizeRoleIDs(webhook.RoleIDs)
		webhook.Template = normalizeTemplate(webhook.Template)
		if username, avatar, err := normalizeWebhookIdentity(webhook.Username, webhook.AvatarURL); err == nil {
			webhook.Username, webhook.AvatarURL = username, avatar
		} else {
			webhook.Username, webhook.AvatarURL = "", ""
		}
		if threadID, err := normalizeThreadID(webhook.ThreadID); err == nil {
			webhook.ThreadID = threadID
		} else {
			webhook.ThreadID = ""
		}
		if buttons, err := normalizeButtons(webhook.Buttons); err == nil {
			webhook.Buttons = buttons
		} else {
			webhook.Buttons = nil
		}
		webhook.UpdateSeconds = normalizeUpdateSeconds(webhook.UpdateSeconds)
		webhook.Cleanup = normalizeCleanupSettings(webhook.Cleanup)
	}

	for i := range cfg.Channels {
		channel := &cfg.Channels[i]
		if channel.ID == "" {
			channel.ID = newID()
		}
		if channel.DisplayName == "" {
			channel.DisplayName = channel.Login
		}
		if channel.DiscordID != "" {
			if id, err := normalizeDiscordID(channel.DiscordID); err == nil {
				channel.DiscordID = id
			} else {
				channel.DiscordID = ""
			}
		}
		channel.Filters = normalizeStreamFilters(channel.Filters)
		seen := make(map[string]bool, len(channel.Destinations))
		destinations := make([]Destination, 0, len(channel.Destinations))
		for _, destination := range channel.Destinations {
			if destination.WebhookID == "" || !webhookIDs[destination.WebhookID] || seen[destination.WebhookID] {
				continue
			}
			seen[destination.WebhookID] = true
			destination.RetryUntil = normalizeRetryUntil(destination.RetryUntil)
			if destination.Template != nil {
				normalized := normalizeTemplate(*destination.Template)
				destination.Template = &normalized
			}
			destination.LiveMessage = normalizeLiveMessage(destination.LiveMessage)
			destinations = append(destinations, destination)
		}
		channel.Destinations = destinations
	}
}

func cloneConfig(cfg Config) Config {
	clone := cfg
	clone.Channels = make([]Channel, len(cfg.Channels))
	for i, channel := range cfg.Channels {
		clone.Channels[i] = channel
		clone.Channels[i].Destinations = make([]Destination, len(channel.Destinations))
		for j, destination := range channel.Destinations {
			clone.Channels[i].Destinations[j] = destination
			if destination.Template != nil {
				template := cloneTemplate(*destination.Template)
				clone.Channels[i].Destinations[j].Template = &template
			}
			clone.Channels[i].Destinations[j].LiveMessage = cloneLiveMessage(destination.LiveMessage)
		}
		clone.Channels[i].Filters.IncludeGames = append([]string(nil), channel.Filters.IncludeGames...)
		clone.Channels[i].Filters.ExcludeGames = append([]string(nil), channel.Filters.ExcludeGames...)
		clone.Channels[i].Filters.IncludeTitles = append([]string(nil), channel.Filters.IncludeTitles...)
		clone.Channels[i].Filters.ExcludeTitles = append([]string(nil), channel.Filters.ExcludeTitles...)
		clone.Channels[i].Filters.AllowedDays = append([]int(nil), channel.Filters.AllowedDays...)
	}
	clone.Webhooks = make([]Webhook, len(cfg.Webhooks))
	for i, webhook := range cfg.Webhooks {
		clone.Webhooks[i] = webhook
		clone.Webhooks[i].RoleIDs = append([]string(nil), webhook.RoleIDs...)
		clone.Webhooks[i].Buttons = append([]TemplateButton(nil), webhook.Buttons...)
		clone.Webhooks[i].Template = cloneTemplate(webhook.Template)
		clone.Webhooks[i].Cleanup = cloneCleanupSettings(webhook.Cleanup)
	}
	return clone
}

func cloneTemplate(template Template) Template {
	clone := template
	if template.PingStreamer != nil {
		value := *template.PingStreamer
		clone.PingStreamer = &value
	}
	if template.PingRoles != nil {
		value := *template.PingRoles
		clone.PingRoles = &value
	}
	clone.CustomFields = cloneTemplateFields(template.CustomFields)
	clone.FieldOrder = cloneStringSlice(template.FieldOrder)
	return clone
}

func boolPointerValue(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}
