package main

import "strings"

// routeSettings is the effective configuration for one channel route after
// layering its Destination overrides on top of the shared destination webhook.
type routeSettings struct {
	Username     string
	AvatarURL    string
	Template     Template
	ThreadID     string
	ThreadName   string
	Buttons      []TemplateButton
	Cleanup      CleanupSettings
	MentionRules *MentionRules
}

// routeSettingsFor resolves one route's effective identity, template, thread
// target, buttons, cleanup policy, and mention rules. Non-empty and non-nil
// Destination overrides win over the shared webhook settings. The optional
// game argument selects a per-game template variant when no route template
// override is present.
func routeSettingsFor(destination Destination, webhook Webhook, game ...string) routeSettings {
	currentGame := ""
	if len(game) > 0 {
		currentGame = game[0]
	}

	username := strings.TrimSpace(webhook.Username)
	if value := strings.TrimSpace(destination.Username); value != "" {
		username = value
	}
	avatarURL := strings.TrimSpace(webhook.AvatarURL)
	if value := strings.TrimSpace(destination.AvatarURL); value != "" {
		avatarURL = value
	}

	threadID := strings.TrimSpace(webhook.ThreadID)
	if value := strings.TrimSpace(destination.ThreadID); value != "" {
		threadID = value
	}
	threadName := strings.TrimSpace(webhook.ThreadName)
	if value := strings.TrimSpace(destination.ThreadName); value != "" {
		threadName = value
	}

	buttons := webhook.Buttons
	if len(destination.Buttons) > 0 {
		buttons = destination.Buttons
	}

	cleanup := normalizeCleanupSettings(webhook.Cleanup)
	if destination.Cleanup != nil {
		cleanup = normalizeCleanupSettings(*destination.Cleanup)
	}

	return routeSettings{
		Username:     username,
		AvatarURL:    avatarURL,
		Template:     templateForRoute(webhook, &destination, currentGame),
		ThreadID:     threadID,
		ThreadName:   threadName,
		Buttons:      buttons,
		Cleanup:      cleanup,
		MentionRules: normalizeMentionRules(webhook.MentionRules),
	}
}

// templateForRoute picks the effective template for a route: a route-level
// override wins, then a per-game variant, then the webhook template. Mention
// toggles are destination-wide safety settings, so an override or variant
// inherits them from the webhook template.
func templateForRoute(webhook Webhook, destination *Destination, game string) Template {
	base := normalizeTemplate(webhook.Template)
	if destination != nil && destination.Template != nil {
		template := normalizeTemplate(*destination.Template)
		template.PingStreamer = cloneBoolPointer(base.PingStreamer)
		template.PingRoles = cloneBoolPointer(base.PingRoles)
		template.AllowEveryone = base.AllowEveryone
		return template
	}
	return templateForGame(webhook, game)
}

// templateForGame returns the webhook's per-game variant when the current game
// matches case-insensitively, otherwise the base template.
func templateForGame(webhook Webhook, game string) Template {
	base := normalizeTemplate(webhook.Template)
	game = strings.TrimSpace(game)
	if game == "" {
		return base
	}
	for _, variant := range webhook.TemplateVariants {
		if !strings.EqualFold(strings.TrimSpace(variant.Game), game) {
			continue
		}
		template := normalizeTemplate(variant.Template)
		template.PingStreamer = cloneBoolPointer(base.PingStreamer)
		template.PingRoles = cloneBoolPointer(base.PingRoles)
		template.AllowEveryone = base.AllowEveryone
		return template
	}
	return base
}
