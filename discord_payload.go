package main

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
	"unicode/utf8"
)

func buildPayload(webhook Webhook, info StreamInfo, now time.Time, example bool) discordWebhookPayload {
	return buildPayloadWithTemplate(webhook, webhook.Template, info, now, example)
}

func routeTemplateFor(webhook Webhook, destination *Destination) Template {
	if destination != nil && destination.Template != nil {
		template := *destination.Template
		// Mention controls are destination-wide safety settings, so a route
		// template cannot silently widen or narrow them.
		template.PingStreamer = webhook.Template.PingStreamer
		template.PingRoles = webhook.Template.PingRoles
		template.AllowEveryone = webhook.Template.AllowEveryone
		return template
	}
	return webhook.Template
}

func buildPayloadForDestination(webhook Webhook, destination *Destination, info StreamInfo, now time.Time, example bool) discordWebhookPayload {
	return buildPayloadWithTemplate(webhook, routeTemplateFor(webhook, destination), info, now, example)
}

func buildPayloadWithTemplate(webhook Webhook, rawTemplate Template, info StreamInfo, now time.Time, example bool) discordWebhookPayload {
	template := normalizeTemplate(rawTemplate)
	content := renderMessageWithTemplate(template.Content, info, webhook, template, now)
	if example {
		if content != "" {
			content = "🧪 **Example:** " + content
		} else {
			content = "🧪 **Example**"
		}
	}

	embed := discordEmbed{
		Title:       renderMessageWithTemplate(template.EmbedTitle, info, webhook, template, now),
		URL:         info.URL,
		Description: renderMessageWithTemplate(template.EmbedDescription, info, webhook, template, now),
		Timestamp:   now.UTC().Format(time.RFC3339),
	}
	if color, err := parseHexColor(template.Color); err == nil {
		embed.Color = color
	}
	if template.ShowAuthor {
		embed.Author = &discordAuthor{
			Name:    info.Streamer,
			URL:     info.URL,
			IconURL: info.AvatarURL,
		}
	}

	fields := map[string]discordField{}
	if template.ShowGame && strings.TrimSpace(info.Game) != "" {
		fields["game"] = discordField{Name: "Game", Value: info.Game, Inline: true}
	}
	if template.ShowViewers {
		value := "—"
		if info.Live {
			value = formatutil.Count(info.Viewers)
		}
		fields["viewers"] = discordField{Name: "Viewers", Value: value, Inline: true}
	}
	if template.ShowLiveSince && !info.StartedAt.IsZero() {
		if info.Live {
			fields["live"] = discordField{
				Name:   "Live since",
				Value:  fmt.Sprintf("<t:%d:R>", info.StartedAt.Unix()),
				Inline: true,
			}
		} else {
			fields["live"] = discordField{
				Name:   "Last live",
				Value:  fmt.Sprintf("<t:%d:F>", info.StartedAt.Unix()),
				Inline: true,
			}
		}
	}
	for index, custom := range template.CustomFields {
		name := strings.TrimSpace(renderMessageWithTemplate(custom.Name, info, webhook, template, now))
		value := strings.TrimSpace(renderMessageWithTemplate(custom.Value, info, webhook, template, now))
		if name == "" || value == "" {
			continue
		}
		if utf8.RuneCountInString(name) > maxCustomFieldName {
			name = string([]rune(name)[:maxCustomFieldName])
		}
		if utf8.RuneCountInString(value) > maxCustomFieldValue {
			value = string([]rune(value)[:maxCustomFieldValue])
		}
		fields[fmt.Sprintf("custom:%d", index)] = discordField{Name: name, Value: value, Inline: custom.Inline}
	}
	embed.Fields = orderedFields(fields, template.FieldOrder)

	if template.ShowImage && strings.TrimSpace(info.Thumbnail) != "" {
		embed.Image = &discordImage{URL: withCacheBuster(info.Thumbnail)}
	}
	footer := renderMessageWithTemplate(template.Footer, info, webhook, template, now)
	if example {
		if footer != "" {
			footer += " • Example"
		} else {
			footer = "Example"
		}
	}
	if footer != "" {
		embed.Footer = &discordFooter{Text: footer}
	}

	return discordWebhookPayload{
		Content:         content,
		Username:        webhook.Username,
		AvatarURL:       webhook.AvatarURL,
		Embeds:          []discordEmbed{embed},
		AllowedMentions: allowedMentionsForTemplate(webhook, template, info),
		Components:      buildLinkComponents(webhook, template, info, now),
	}
}

func orderedFields(fields map[string]discordField, order []string) []discordField {
	if len(fields) == 0 {
		return nil
	}
	used := map[string]bool{}
	result := make([]discordField, 0, len(fields))
	appendField := func(key string) {
		if used[key] {
			return
		}
		field, ok := fields[key]
		if !ok {
			return
		}
		used[key] = true
		result = append(result, field)
	}
	for _, key := range order {
		appendField(key)
	}
	for _, key := range []string{"game", "viewers", "live"} {
		appendField(key)
	}
	for index := 0; index < maxCustomFields; index++ {
		appendField(fmt.Sprintf("custom:%d", index))
	}
	return result
}

func buildLinkComponents(webhook Webhook, template Template, info StreamInfo, now time.Time) []discordComponent {
	if len(webhook.Buttons) == 0 {
		return nil
	}
	buttons := make([]discordButton, 0, len(webhook.Buttons))
	for _, button := range webhook.Buttons {
		label := strings.TrimSpace(renderMessageWithTemplate(button.Label, info, webhook, template, now))
		target := strings.TrimSpace(renderMessageWithTemplate(button.URL, info, webhook, template, now))
		if label == "" || target == "" {
			continue
		}
		if utf8.RuneCountInString(label) > maxButtonLabel {
			label = string([]rune(label)[:maxButtonLabel])
		}
		parsed, err := url.Parse(target)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			continue
		}
		buttons = append(buttons, discordButton{Type: 2, Style: 5, Label: label, URL: target})
	}
	if len(buttons) == 0 {
		return nil
	}
	return []discordComponent{{Type: 1, Components: buttons}}
}

func allowedMentionsFor(webhook Webhook, info StreamInfo) *discordAllowedMentions {
	return allowedMentionsForTemplate(webhook, webhook.Template, info)
}

func allowedMentionsForTemplate(webhook Webhook, rawTemplate Template, info StreamInfo) *discordAllowedMentions {
	template := normalizeTemplate(rawTemplate)
	allowed := &discordAllowedMentions{Parse: []string{}}
	if streamerPingEnabled(template) {
		if id, err := normalizeDiscordID(info.DiscordID); err == nil && id != "" {
			allowed.Users = []string{id}
		}
	}
	if rolePingEnabled(template) {
		allowed.Roles = sanitizeRoleIDs(webhook.RoleIDs)
	}
	if template.AllowEveryone {
		allowed.Parse = []string{"everyone"}
	}
	return allowed
}

func buildTestWebhookPayload(now time.Time) discordWebhookPayload {
	return discordWebhookPayload{
		Content: "✅ **" + appName + " is connected.**",
		Embeds: []discordEmbed{{
			Title:       "Webhook test",
			Description: "If you can see this, your Discord destination is working.",
			Color:       0x57F287,
			Footer:      &discordFooter{Text: appName + " v" + Version},
			Timestamp:   now.UTC().Format(time.RFC3339),
		}},
		AllowedMentions: &discordAllowedMentions{Parse: []string{}},
	}
}
