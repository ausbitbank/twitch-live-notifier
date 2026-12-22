package main

import (
	"strings"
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

func defaultReminderTemplate() Template {
	pingStreamer := false
	pingRoles := false
	return Template{
		Content:          "⏰ **{streamer}** goes live in {starts_in}: **{title}**",
		EmbedTitle:       "{title}",
		EmbedDescription: "Starting {scheduled_start} — {game}",
		Footer:           appName,
		Color:            "#9146FF",
		ShowAuthor:       true,
		PingStreamer:     &pingStreamer,
		PingRoles:        &pingRoles,
	}
}

func normalizeCleanupSettings(cleanup CleanupSettings) CleanupSettings {
	cleanup.Mode = CleanupMode(strings.ToLower(strings.TrimSpace(string(cleanup.Mode))))
	if !isCleanupMode(cleanup.Mode) || cleanup.Mode == cleanupAliasOff || cleanup.Mode == cleanupAliasNone {
		// Unknown values and legacy spellings all mean cleanup is disabled.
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
	if cleanup.ExpireAfterSeconds < 0 {
		cleanup.ExpireAfterSeconds = 0
	}
	if cleanup.ExpireAfterSeconds > 0 {
		if cleanup.ExpireAfterSeconds < 60 {
			cleanup.ExpireAfterSeconds = 60
		}
		if cleanup.ExpireAfterSeconds > 604800 {
			cleanup.ExpireAfterSeconds = 604800
		}
	}
	if cleanup.Mode != cleanupEdit && cleanup.Mode != cleanupPost {
		cleanup.BackfillVOD = false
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
