package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

func parseBulkLoginInput(values []string) []string {
	entries := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.FieldsFunc(value, func(character rune) bool {
			return character == '\n' || character == '\r' || character == ',' || character == ';' ||
				character == '\t'
		}) {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				entries = append(entries, trimmed)
			}
		}
	}
	return entries
}

var (
	importHrefPattern      = regexp.MustCompile(`(?is)href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	importTwitchURLPattern = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?twitch\.tv/([A-Za-z0-9_]{1,25})`)
)

// reservedTwitchLogins are first-path segments that are Twitch pages rather
// than channels. The bookmarklet keeps the same list in JavaScript.
var reservedTwitchLogins = map[string]bool{
	"about": true, "activate": true, "app": true, "apps": true, "auth": true,
	"browse": true, "careers": true, "channel": true, "channels": true,
	"collections": true, "communities": true, "contact": true, "creatorcamp": true,
	"dashboard": true, "directory": true, "download": true, "downloads": true,
	"drops": true, "embed": true, "esports": true, "following": true,
	"friends": true, "gift": true, "help": true, "home": true, "index": true,
	"inventory": true, "jobs": true, "legal": true, "login": true, "logout": true,
	"messages": true, "mobile": true, "moderation": true, "notifications": true,
	"p": true, "partner": true, "player": true, "popout": true,
	"preferences": true, "prime": true, "privacy": true, "search": true,
	"settings": true, "signup": true, "store": true, "subscriptions": true,
	"support": true, "team": true, "teams": true, "tos": true, "turbo": true,
	"videos": true, "wallet": true, "watch": true,
}

func isReservedTwitchLogin(login string) bool {
	return reservedTwitchLogins[strings.ToLower(strings.TrimSpace(login))]
}

// parseImportJSON accepts common exports such as [{"login":"alpha"}, ...],
// {"follows":[...]}, or an array of plain strings. It is deliberately
// conservative about object keys so a title or unrelated field is not imported
// as a channel.
func parseImportJSON(text string) ([]string, bool) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return nil, false
	}
	entries := make([]string, 0)
	var walk func(any)
	walk = func(node any) {
		switch typed := node.(type) {
		case string:
			entries = append(entries, typed)
		case []any:
			for _, item := range typed {
				walk(item)
			}
		case map[string]any:
			// Prefer explicit identity fields. Falling back to display names
			// only when no login-like key exists avoids importing "AlphaTV"
			// when the real login is "alpha".
			walkedIdentity := false
			for _, key := range []string{"login", "channel_login", "username", "user"} {
				if item, ok := typed[key]; ok {
					walk(item)
					walkedIdentity = true
				}
			}
			for _, key := range []string{"logins", "follows", "following", "followed_channels", "channels", "streamers", "data", "items"} {
				if item, ok := typed[key]; ok {
					walk(item)
				}
			}
			if !walkedIdentity {
				for _, key := range []string{"name", "display_name", "channel"} {
					if item, ok := typed[key]; ok {
						walk(item)
						walkedIdentity = true
					}
				}
			}
		}
	}
	walk(value)
	return entries, true
}

// parseImportLogins accepts plain paste (newline/comma/semicolon), Twitch
// URLs, JSON exports, and HTML saved from a following page. Only the raw text
// size is bounded here; ImportChannels enforces the unique-login cap after
// parsing.
func parseImportLogins(values []string) ([]string, error) {
	total := 0
	for _, value := range values {
		total += len(value)
		if total > bulkImportMaxTextBytes {
			return nil, errors.New("the pasted list is too large (max 2 MB)")
		}
	}

	entries := make([]string, 0, len(values))
	for _, value := range values {
		text := strings.TrimSpace(value)
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") {
			if parsed, ok := parseImportJSON(text); ok {
				entries = append(entries, parsed...)
				continue
			}
		}
		if strings.ContainsAny(text, "<>") {
			entries = append(entries, parseImportHTML(text)...)
			continue
		}
		entries = append(entries, parseBulkLoginInput([]string{text})...)
	}
	return entries, nil
}

// parseImportHTML is deliberately tolerant of saved pages: it reads quoted,
// single-quoted, and unquoted href attributes as well as absolute
// twitch.tv/login mentions anywhere in the markup.
func parseImportHTML(text string) []string {
	entries := make([]string, 0)
	seen := make(map[string]bool)
	add := func(candidate string) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			return
		}
		key := strings.ToLower(candidate)
		if seen[key] {
			return
		}
		seen[key] = true
		entries = append(entries, candidate)
	}

	for _, match := range importHrefPattern.FindAllStringSubmatch(text, -1) {
		value := ""
		for index := 1; index < len(match); index++ {
			if strings.TrimSpace(match[index]) != "" {
				value = match[index]
				break
			}
		}
		if login, ok := loginFromImportHref(value); ok {
			add(login)
		}
	}
	for _, match := range importTwitchURLPattern.FindAllStringSubmatch(text, -1) {
		if login, ok := loginFromImportHref(match[0]); ok {
			add(login)
		}
	}
	return entries
}

// loginFromImportHref turns a saved-page link into a channel login. It accepts
// relative channel paths ("/streamer"), absolute twitch.tv URLs, and bare
// logins, and rejects reserved Twitch routes.
func loginFromImportHref(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "#") ||
		strings.HasPrefix(strings.ToLower(value), "javascript:") {
		return "", false
	}

	lower := strings.ToLower(value)
	path := ""
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"), strings.HasPrefix(value, "//"),
		strings.HasPrefix(lower, "twitch.tv/"), strings.HasPrefix(lower, "www.twitch.tv/"):
		parseValue := value
		if strings.HasPrefix(parseValue, "//") {
			parseValue = "https:" + parseValue
		} else if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			parseValue = "https://" + parseValue
		}
		parsed, err := url.Parse(parseValue)
		if err != nil {
			return "", false
		}
		host := strings.ToLower(parsed.Hostname())
		if host != "twitch.tv" && !strings.HasSuffix(host, ".twitch.tv") {
			return "", false
		}
		path = parsed.Path
	case strings.HasPrefix(value, "/"):
		path = value
	case !strings.ContainsAny(value, "/?#"):
		path = value
	default:
		return "", false
	}

	path = strings.TrimPrefix(path, "/")
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	path = strings.Trim(path, "/")
	if path == "" || strings.Contains(path, "/") {
		return "", false
	}
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	login, err := normalizeTwitchLogin(path)
	if err != nil || isReservedTwitchLogin(login) {
		return "", false
	}
	return login, true
}
