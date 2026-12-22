package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
	"unicode/utf8"
)

type StreamInfo struct {
	StreamID  string
	Login     string
	Streamer  string
	Title     string
	Game      string
	URL       string
	VODURL    string
	Thumbnail string
	AvatarURL string
	DiscordID string
	Viewers   int
	StartedAt time.Time
	Live      bool
	// ScheduledStart is set for "going live soon" reminders.
	ScheduledStart time.Time
}

type Placeholder struct {
	Token       string `json:"token"`
	Description string `json:"description"`
}

// placeholders may include a fallback, e.g. {game|Just Chatting}. The fallback
// is used when the placeholder resolves to an empty string.
var placeholderPattern = regexp.MustCompile(`\{([A-Za-z0-9_]+)(?:\|([^{}]*))?\}`)

var templatePlaceholders = []Placeholder{
	{"{streamer}", "Twitch display name"},
	{"{title}", "Current stream title"},
	{"{game}", "Game or category"},
	{"{url}", "Twitch channel URL"},
	{"{vod}", "VOD link for the last stream, when available"},
	{"{thumbnail}", "Twitch preview image URL"},
	{"{viewers}", "Viewer count"},
	{"{started}", "Stream start date and time"},
	{"{live_for}", "How long the stream has been live"},
	{"{scheduled_start}", "Scheduled start time for upcoming streams"},
	{"{starts_in}", "Time until an upcoming stream starts"},
	{"{webhook}", "Destination label"},
	{"{channel}", "Twitch login name"},
	{"{discord_mention}", "Optional ping for the streamer's Discord user ID"},
	{"{role_mentions}", "Configured Discord role pings for this destination"},
}

const (
	maxCustomFields     = 10
	maxCustomFieldName  = 256
	maxCustomFieldValue = 1024
)

// templateIsEmpty reports whether a template has no user-visible content.
// Color alone does not make a template non-empty because it is a theme choice.
func templateIsEmpty(t Template) bool {
	return t.Content == "" && t.EmbedTitle == "" && t.EmbedDescription == "" &&
		t.Footer == "" && !t.ShowAuthor && !t.ShowImage && !t.ShowGame &&
		!t.ShowViewers && !t.ShowLiveSince && len(t.CustomFields) == 0
}

func normalizeTemplate(t Template) Template {
	if t.Color == "" {
		t.Color = "#9146FF"
	}
	if templateIsEmpty(t) {
		return defaultTemplate()
	}
	if t.PingStreamer == nil {
		value := true
		t.PingStreamer = &value
	}
	if t.PingRoles == nil {
		value := true
		t.PingRoles = &value
	}
	t.CustomFields = normalizeCustomFields(t.CustomFields)
	t.FieldOrder = normalizeFieldOrder(t.FieldOrder, len(t.CustomFields))
	return t
}

func normalizeCustomFields(input []TemplateField) []TemplateField {
	fields := make([]TemplateField, 0, len(input))
	for _, field := range input {
		name := strings.TrimSpace(field.Name)
		value := strings.TrimSpace(field.Value)
		if name == "" && value == "" {
			continue
		}
		if name == "" {
			name = "Details"
		}
		if utf8.RuneCountInString(name) > maxCustomFieldName {
			name = string([]rune(name)[:maxCustomFieldName])
		}
		if utf8.RuneCountInString(value) > maxCustomFieldValue {
			value = string([]rune(value)[:maxCustomFieldValue])
		}
		fields = append(fields, TemplateField{Name: name, Value: value, Inline: field.Inline})
		if len(fields) == maxCustomFields {
			break
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func normalizeFieldOrder(input []string, customCount int) []string {
	allowed := map[string]bool{"game": true, "viewers": true, "live": true}
	for i := 0; i < customCount; i++ {
		allowed[fmt.Sprintf("custom:%d", i)] = true
	}
	seen := map[string]bool{}
	order := make([]string, 0, len(input))
	for _, raw := range input {
		key := strings.TrimSpace(raw)
		if !allowed[key] || seen[key] {
			continue
		}
		seen[key] = true
		order = append(order, key)
	}
	if len(order) == 0 {
		return nil
	}
	return order
}

func cloneTemplateFields(fields []TemplateField) []TemplateField {
	if len(fields) == 0 {
		return nil
	}
	return append([]TemplateField(nil), fields...)
}

func cloneStringSlice(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return append([]string(nil), values...)
}

func streamerPingEnabled(template Template) bool {
	return boolPointerValue(template.PingStreamer, true)
}

func rolePingEnabled(template Template) bool {
	return boolPointerValue(template.PingRoles, true)
}

func validateTemplate(t Template) (Template, error) {
	if len(t.CustomFields) > maxCustomFields {
		return Template{}, fmt.Errorf("add at most %d custom fields", maxCustomFields)
	}
	for _, field := range t.CustomFields {
		if utf8.RuneCountInString(strings.TrimSpace(field.Name)) > maxCustomFieldName {
			return Template{}, fmt.Errorf("custom field names must be %d characters or fewer", maxCustomFieldName)
		}
		if utf8.RuneCountInString(strings.TrimSpace(field.Value)) > maxCustomFieldValue {
			return Template{}, fmt.Errorf("custom field values must be %d characters or fewer", maxCustomFieldValue)
		}
	}
	t = normalizeTemplate(t)
	if utf8.RuneCountInString(t.Content) > 2000 {
		return Template{}, fmt.Errorf("message content is over Discord's 2,000 character limit")
	}
	if utf8.RuneCountInString(t.EmbedTitle) > 256 {
		return Template{}, fmt.Errorf("embed title is over Discord's 256 character limit")
	}
	if utf8.RuneCountInString(t.EmbedDescription) > 4096 {
		return Template{}, fmt.Errorf("embed description is over Discord's 4,096 character limit")
	}
	if utf8.RuneCountInString(t.Footer) > 2048 {
		return Template{}, fmt.Errorf("footer is over Discord's 2,048 character limit")
	}
	embedLength := utf8.RuneCountInString(t.EmbedTitle) + utf8.RuneCountInString(t.EmbedDescription) + utf8.RuneCountInString(t.Footer)
	for _, field := range t.CustomFields {
		embedLength += utf8.RuneCountInString(field.Name) + utf8.RuneCountInString(field.Value)
	}
	if embedLength > 5600 {
		return Template{}, fmt.Errorf("the embed text is too long for Discord")
	}
	if _, err := parseHexColor(t.Color); err != nil {
		return Template{}, err
	}
	if strings.TrimSpace(t.Content) == "" && strings.TrimSpace(t.EmbedTitle) == "" && strings.TrimSpace(t.EmbedDescription) == "" && len(t.CustomFields) == 0 {
		return Template{}, fmt.Errorf("add some message content or embed text")
	}
	return t, nil
}

func parseHexColor(value string) (int, error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "#")
	if len(value) != 6 {
		return 0, fmt.Errorf("choose a six-digit hex color")
	}
	number, err := strconv.ParseInt(value, 16, 32)
	if err != nil {
		return 0, fmt.Errorf("choose a valid hex color")
	}
	return int(number), nil
}

func renderTemplate(text string, info StreamInfo, webhookLabel string, now time.Time) string {
	return renderMessage(text, info, Webhook{Label: webhookLabel, Template: defaultTemplate()}, now)
}

func renderMessage(text string, info StreamInfo, webhook Webhook, now time.Time) string {
	return renderMessageWithTemplate(text, info, webhook, webhook.Template, now)
}

func renderMessageWithTemplate(text string, info StreamInfo, webhook Webhook, rawTemplate Template, now time.Time) string {
	template := normalizeTemplate(rawTemplate)
	plan := mentionPlanFor(webhook, template, info, Channel{}, now)
	return renderMessageWithPlan(text, info, webhook, template, now, plan)
}

func renderMessageWithPlan(text string, info StreamInfo, webhook Webhook, template Template, now time.Time, plan mentionPlan) string {
	template = normalizeTemplate(template)
	liveFor := "Ended"
	if info.Live && !info.StartedAt.IsZero() {
		liveFor = formatutil.Duration(now.Sub(info.StartedAt))
	} else if !info.Live && !info.ScheduledStart.IsZero() {
		if remaining := info.ScheduledStart.Sub(now); remaining > 0 {
			liveFor = formatutil.Duration(remaining)
		} else {
			liveFor = "starting now"
		}
	}
	started := "—"
	if !info.StartedAt.IsZero() {
		started = info.StartedAt.Local().Format("Jan 2, 2006 at 3:04 PM")
	}
	viewers := "—"
	if info.Live {
		viewers = formatutil.Count(info.Viewers)
	}
	scheduledStart := ""
	if !info.ScheduledStart.IsZero() {
		scheduledStart = info.ScheduledStart.Local().Format("Jan 2, 2006 at 3:04 PM")
	}
	startsIn := ""
	if !info.Live && !info.ScheduledStart.IsZero() {
		if remaining := info.ScheduledStart.Sub(now); remaining > 0 {
			startsIn = formatutil.Duration(remaining)
		} else {
			startsIn = "starting now"
		}
	}
	discordMention := "@" + info.Streamer
	if plan.Streamer {
		if id, err := normalizeDiscordID(info.DiscordID); err == nil && id != "" {
			discordMention = "<@" + id + ">"
		}
	}
	roleMentions := ""
	if plan.Roles {
		roleMentions = formatRoleMentions(webhook.RoleIDs)
	}

	values := map[string]string{
		"streamer":        info.Streamer,
		"title":           info.Title,
		"game":            info.Game,
		"url":             info.URL,
		"vod":             info.VODURL,
		"thumbnail":       info.Thumbnail,
		"viewers":         viewers,
		"started":         started,
		"live_for":        liveFor,
		"scheduled_start": scheduledStart,
		"starts_in":       startsIn,
		"webhook":         webhook.Label,
		"channel":         info.Login,
		"discord_mention": discordMention,
		"role_mentions":   roleMentions,
	}
	return placeholderPattern.ReplaceAllStringFunc(text, func(token string) string {
		match := placeholderPattern.FindStringSubmatch(token)
		if len(match) == 0 {
			return token
		}
		value, ok := values[match[1]]
		if !ok {
			return token
		}
		if strings.TrimSpace(value) == "" && len(match) > 2 {
			return match[2]
		}
		return value
	})
}

func formatRoleMentions(roleIDs []string) string {
	roles := sanitizeRoleIDs(roleIDs)
	if len(roles) == 0 {
		return ""
	}
	parts := make([]string, 0, len(roles))
	for _, id := range roles {
		parts = append(parts, "<@&"+id+">")
	}
	return strings.Join(parts, " ")
}

func unknownPlaceholders(text string) []string {
	known := make(map[string]bool, len(templatePlaceholders))
	for _, placeholder := range templatePlaceholders {
		known[placeholder.Token] = true
	}
	seen := map[string]bool{}
	var unknown []string
	for _, match := range placeholderPattern.FindAllStringSubmatch(text, -1) {
		token := match[0]
		name := "{" + match[1] + "}"
		if known[name] {
			continue
		}
		if !seen[token] {
			seen[token] = true
			unknown = append(unknown, token)
		}
	}
	return unknown
}
