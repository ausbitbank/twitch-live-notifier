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
	return buildPayloadForDestination(webhook, nil, info, now, example)
}

func buildPayloadForDestination(webhook Webhook, destination *Destination, info StreamInfo, now time.Time, example bool) discordWebhookPayload {
	dest := Destination{}
	if destination != nil {
		dest = *destination
	}
	route := routeSettingsFor(dest, webhook, info.Game)
	plan := mentionPlanFor(webhook, route.Template, info, Channel{}, now)
	return buildPayloadForRoute(webhook, route, info, now, example, plan)
}

func buildPayloadWithTemplate(webhook Webhook, rawTemplate Template, info StreamInfo, now time.Time, example bool) discordWebhookPayload {
	template := normalizeTemplate(rawTemplate)
	route := routeSettingsFor(Destination{}, webhook, info.Game)
	route.Template = template
	route.Username = webhook.Username
	route.AvatarURL = webhook.AvatarURL
	route.Buttons = webhook.Buttons
	plan := mentionPlanFor(webhook, template, info, Channel{}, now)
	return buildPayloadForRoute(webhook, route, info, now, example, plan)
}

func buildPayloadForRoute(webhook Webhook, route routeSettings, info StreamInfo, now time.Time, example bool, plan mentionPlan) discordWebhookPayload {
	template := normalizeTemplate(route.Template)
	content := renderMessageWithPlan(template.Content, info, webhook, template, now, plan)
	if example {
		if content != "" {
			content = "🧪 **Example:** " + content
		} else {
			content = "🧪 **Example**"
		}
	}

	embed := discordEmbed{
		Title:       renderMessageWithPlan(template.EmbedTitle, info, webhook, template, now, plan),
		URL:         info.URL,
		Description: renderMessageWithPlan(template.EmbedDescription, info, webhook, template, now, plan),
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
		name := strings.TrimSpace(renderMessageWithPlan(custom.Name, info, webhook, template, now, plan))
		value := strings.TrimSpace(renderMessageWithPlan(custom.Value, info, webhook, template, now, plan))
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
	footer := renderMessageWithPlan(template.Footer, info, webhook, template, now, plan)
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
		Username:        route.Username,
		AvatarURL:       route.AvatarURL,
		Embeds:          []discordEmbed{embed},
		AllowedMentions: allowedMentionsForPlan(webhook, template, info, plan),
		Components:      buildLinkComponents(route.Buttons, webhook, template, info, now, plan),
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
	for index := range maxCustomFields {
		appendField(fmt.Sprintf("custom:%d", index))
	}
	return result
}

func buildLinkComponents(buttons []TemplateButton, webhook Webhook, template Template, info StreamInfo, now time.Time, plan mentionPlan) []discordComponent {
	if len(buttons) == 0 {
		return nil
	}
	rendered := make([]discordButton, 0, len(buttons))
	for _, button := range buttons {
		label := strings.TrimSpace(renderMessageWithPlan(button.Label, info, webhook, template, now, plan))
		target := strings.TrimSpace(renderMessageWithPlan(button.URL, info, webhook, template, now, plan))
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
		rendered = append(rendered, discordButton{Type: 2, Style: 5, Label: label, URL: target})
	}
	if len(rendered) == 0 {
		return nil
	}
	return []discordComponent{{Type: 1, Components: rendered}}
}

func allowedMentionsFor(webhook Webhook, info StreamInfo) *discordAllowedMentions {
	return allowedMentionsForTemplate(webhook, webhook.Template, info)
}

func allowedMentionsForTemplate(webhook Webhook, rawTemplate Template, info StreamInfo) *discordAllowedMentions {
	template := normalizeTemplate(rawTemplate)
	plan := mentionPlanFor(webhook, template, info, Channel{}, time.Now())
	return allowedMentionsForPlan(webhook, template, info, plan)
}

func allowedMentionsForPlan(webhook Webhook, template Template, info StreamInfo, plan mentionPlan) *discordAllowedMentions {
	template = normalizeTemplate(template)
	allowed := &discordAllowedMentions{Parse: []string{}}
	if plan.Streamer {
		if id, err := normalizeDiscordID(info.DiscordID); err == nil && id != "" {
			allowed.Users = []string{id}
		}
	}
	if plan.Roles {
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
