package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

func normalizeDiscordID(input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", nil
	}
	if match := discordMentionRE.FindStringSubmatch(value); match != nil {
		value = match[1]
	} else if match := discordUserURLRE.FindStringSubmatch(value); match != nil {
		value = match[1]
	}
	if !discordIDPattern.MatchString(value) {
		return "", errors.New("Discord user IDs are 17–20 digit numbers; paste the ID or profile URL")
	}
	return value, nil
}

func normalizeRoleID(input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", nil
	}
	if match := discordRoleMentionRE.FindStringSubmatch(value); match != nil {
		value = match[1]
	}
	if !discordIDPattern.MatchString(value) {
		return "", errors.New("Discord role IDs are 17–20 digit numbers; paste the ID or <@&role> mention")
	}
	return value, nil
}

// normalizeRoleIDs validates user input and returns a stable, deduplicated
// list. Discord accepts up to 100 allowed roles; ten keeps the UI manageable.
func normalizeRoleIDs(input []string) ([]string, error) {
	seen := make(map[string]bool, len(input))
	roles := make([]string, 0, len(input))
	for _, raw := range input {
		id, err := normalizeRoleID(raw)
		if err != nil {
			return nil, err
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		roles = append(roles, id)
		if len(roles) > 10 {
			return nil, errors.New("add at most 10 role pings per destination")
		}
	}
	if len(roles) == 0 {
		return nil, nil
	}
	return roles, nil
}

// sanitizeRoleIDs is the non-failing config-loading variant.
func sanitizeRoleIDs(input []string) []string {
	seen := make(map[string]bool, len(input))
	roles := make([]string, 0, len(input))
	for _, raw := range input {
		id, err := normalizeRoleID(raw)
		if err != nil || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		roles = append(roles, id)
		if len(roles) == 10 {
			break
		}
	}
	if len(roles) == 0 {
		return nil
	}
	return roles
}

func normalizeWebhookIdentity(username, avatarURL string) (string, string, error) {
	username = strings.TrimSpace(username)
	if len([]rune(username)) > 80 {
		return "", "", errors.New("webhook names must be 80 characters or fewer")
	}
	avatarURL = strings.TrimSpace(avatarURL)
	if avatarURL == "" {
		return username, "", nil
	}
	parsed, err := url.Parse(avatarURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", "", errors.New("avatar URLs must be a normal http(s) URL")
	}
	if len(avatarURL) > 2048 {
		return "", "", errors.New("avatar URLs must be 2,048 characters or fewer")
	}
	return username, avatarURL, nil
}

func normalizeButtons(input []TemplateButton) ([]TemplateButton, error) {
	if len(input) == 0 {
		return nil, nil
	}
	if len(input) > maxWebhookButtons {
		return nil, fmt.Errorf("add at most %d link buttons per destination", maxWebhookButtons)
	}
	buttons := make([]TemplateButton, 0, len(input))
	for _, raw := range input {
		label := strings.TrimSpace(raw.Label)
		buttonURL := strings.TrimSpace(raw.URL)
		if label == "" && buttonURL == "" {
			continue
		}
		if label == "" {
			return nil, errors.New("every link button needs a label")
		}
		if utf8.RuneCountInString(label) > maxButtonLabel {
			return nil, errors.New("button labels must be 80 characters or fewer")
		}
		if buttonURL == "" {
			return nil, errors.New("every link button needs a URL")
		}
		candidate := placeholderPattern.ReplaceAllString(buttonURL, "https://example.com/x")
		parsed, err := url.Parse(candidate)
		if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return nil, errors.New("button URLs must be normal http(s) links")
		}
		buttons = append(buttons, TemplateButton{Label: label, URL: buttonURL})
	}
	if len(buttons) == 0 {
		return nil, nil
	}
	return buttons, nil
}

func normalizeThreadID(input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", nil
	}
	if !discordIDPattern.MatchString(value) {
		return "", errors.New("thread IDs are 17–20 digit numbers; paste the thread ID")
	}
	return value, nil
}

func normalizeThreadName(input string) (string, error) {
	value := strings.Join(strings.Fields(strings.TrimSpace(input)), " ")
	if value == "" {
		return "", nil
	}
	if utf8.RuneCountInString(value) > 100 {
		return "", errors.New("forum thread names must be 100 characters or fewer")
	}
	return value, nil
}

func validateCleanupSettings(cleanup CleanupSettings) (CleanupSettings, error) {
	normalized := normalizeCleanupSettings(cleanup)
	rawMode := CleanupMode(strings.ToLower(strings.TrimSpace(string(cleanup.Mode))))
	if rawMode != "" && !isCleanupMode(rawMode) {
		return CleanupSettings{}, errors.New("cleanup must be off, delete, edit, or post")
	}
	if normalized.Mode == cleanupEdit || normalized.Mode == cleanupPost {
		if normalized.Template == nil {
			return CleanupSettings{}, errors.New("add ended-message text for this cleanup mode")
		}
		validated, err := validateTemplate(*normalized.Template)
		if err != nil {
			return CleanupSettings{}, fmt.Errorf("ended message: %w", err)
		}
		normalized.Template = normalizeEndedTemplate(validated)
	}
	if cleanup.ExpireAfterSeconds != 0 && (cleanup.ExpireAfterSeconds < 60 || cleanup.ExpireAfterSeconds > 604800) {
		return CleanupSettings{}, errors.New("ended-message expiry must be between 60 seconds and 7 days")
	}
	if cleanup.BackfillVOD && normalized.Mode != cleanupEdit && normalized.Mode != cleanupPost {
		return CleanupSettings{}, errors.New("VOD backfill requires the edit or post cleanup mode")
	}
	return normalized, nil
}

func normalizeTwitchLogin(input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", errors.New("enter your Twitch username")
	}

	value = strings.TrimPrefix(value, "@")
	lower := strings.ToLower(value)

	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "www.") ||
		strings.Contains(lower, "twitch.tv/") {
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			value = "https://" + value
		}
		u, err := url.Parse(value)
		if err != nil || u.Host == "" {
			return "", errors.New("that does not look like a Twitch username or URL")
		}
		host := strings.ToLower(u.Hostname())
		if host != "twitch.tv" && !strings.HasSuffix(host, ".twitch.tv") {
			return "", errors.New("the URL must be on twitch.tv")
		}
		value = strings.Trim(u.Path, "/")
		if i := strings.IndexByte(value, '/'); i >= 0 {
			value = value[:i]
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return "", errors.New("the Twitch URL is missing a username")
		}
	}

	value = strings.TrimPrefix(value, "@")
	if !twitchLoginPattern.MatchString(value) {
		return "", errors.New("Twitch usernames use 1–25 letters, numbers, or underscores")
	}
	return strings.ToLower(value), nil
}

func normalizeWebhookURL(input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", errors.New("enter your Discord webhook URL")
	}

	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil {
		return "", errors.New("that does not look like a Discord webhook URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("the Discord webhook URL must start with https://")
	}
	host := strings.ToLower(u.Hostname())
	if !discordWebhookHosts[host] {
		return "", errors.New("the URL must be a Discord webhook URL")
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", errors.New("the Discord webhook URL has an unexpected port")
	}

	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "api" || parts[1] != "webhooks" {
		return "", errors.New("the URL must look like https://discord.com/api/webhooks/…")
	}
	if !allDigits(parts[2]) {
		return "", errors.New("the Discord webhook ID is invalid")
	}
	if !webhookTokenPattern.MatchString(parts[3]) {
		return "", errors.New("the Discord webhook token is invalid")
	}

	u.Scheme = "https"
	u.Host = host
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
