package main

import (
	"net"
	"net/url"
	"sort"
	"strings"
)

func normalizeLanguage(language string) string {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "de":
		return "de"
	case "es":
		return "es"
	case "fr":
		return "fr"
	case "pt-br", "pt_br", "pt":
		return "pt-BR"
	case "ja":
		return "ja"
	default:
		return "en"
	}
}

func normalizeCatchUpMissed(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "note":
		return "note"
	case "post":
		return "post"
	default:
		return ""
	}
}

func isHTTPURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func normalizeProxyEntry(value string) (string, error) {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "/") {
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			return "", err
		}
		return network.String(), nil
	}
	ip := net.ParseIP(value)
	if ip == nil {
		return "", &net.ParseError{Type: "IP address", Text: value}
	}
	if v4 := ip.To4(); v4 != nil {
		network := net.IPNet{IP: v4, Mask: net.CIDRMask(32, 32)}
		return network.String(), nil
	}
	network := net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)}
	return network.String(), nil
}

func normalizeTrustedProxies(values []string) []string {
	seen := make(map[string]bool, len(values))
	var result []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		normalized, err := normalizeProxyEntry(value)
		if err != nil || seen[normalized] {
			continue
		}
		seen[normalized] = true
		result = append(result, normalized)
		if len(result) >= 20 {
			break
		}
	}
	return result
}

func normalizeOpsAlerts(ops *OpsAlerts) *OpsAlerts {
	if ops == nil {
		return nil
	}
	normalized := *ops
	normalized.WebhookURL = strings.TrimSpace(normalized.WebhookURL)
	normalized.WebhookURLSecretID = strings.TrimSpace(normalized.WebhookURLSecretID)
	normalized.HeartbeatURL = strings.TrimSpace(normalized.HeartbeatURL)
	if normalized.HeartbeatURL != "" && !isHTTPURL(normalized.HeartbeatURL) {
		normalized.HeartbeatURL = ""
	}
	if normalized.CooldownMinutes == 0 {
		normalized.CooldownMinutes = 30
	}
	if normalized.CooldownMinutes < 1 {
		normalized.CooldownMinutes = 1
	}
	if normalized.CooldownMinutes > 1440 {
		normalized.CooldownMinutes = 1440
	}
	if normalized.FailureThreshold == 0 {
		normalized.FailureThreshold = 3
	}
	if normalized.FailureThreshold < 1 {
		normalized.FailureThreshold = 1
	}
	if normalized.FailureThreshold > 20 {
		normalized.FailureThreshold = 20
	}
	if normalized.WebhookURL == "" && normalized.WebhookURLSecretID == "" && normalized.HeartbeatURL == "" && !normalized.NotifyInvalid {
		return nil
	}
	return &normalized
}

func normalizeGroups(values []string) []string {
	seen := make(map[string]bool, len(values))
	var result []string
	for _, value := range values {
		value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
		if value == "" || len([]rune(value)) > 24 {
			continue
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, value)
		if len(result) >= 10 {
			break
		}
	}
	return result
}

func normalizeMilestones(values []int) []int {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(values))
	var result []int
	for _, value := range values {
		if value < 1 || value > 10_000_000 || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	sort.Ints(result)
	if len(result) > 10 {
		result = result[:10]
	}
	return result
}

func normalizeReminderMinutes(minutes int) int {
	if minutes <= 0 {
		return 0
	}
	if minutes < 5 {
		return 5
	}
	if minutes > 720 {
		return 720
	}
	return minutes
}

func normalizeMentionRules(rules *MentionRules) *MentionRules {
	if rules == nil {
		return nil
	}
	normalized := MentionRules{CooldownMinutes: rules.CooldownMinutes}
	switch strings.ToLower(strings.TrimSpace(rules.Policy)) {
	case "always", "none", "first_of_day":
		normalized.Policy = strings.ToLower(strings.TrimSpace(rules.Policy))
	}
	if normalized.CooldownMinutes < 0 {
		normalized.CooldownMinutes = 0
	}
	if normalized.CooldownMinutes > 1440 {
		normalized.CooldownMinutes = 1440
	}
	seen := make(map[string]bool, len(rules.Games))
	for _, game := range rules.Games {
		game = strings.TrimSpace(game)
		if game == "" || len([]rune(game)) > 100 {
			continue
		}
		key := strings.ToLower(game)
		if seen[key] {
			continue
		}
		seen[key] = true
		normalized.Games = append(normalized.Games, game)
		if len(normalized.Games) >= 25 {
			break
		}
	}
	if normalized.Policy == "" && normalized.CooldownMinutes == 0 && len(normalized.Games) == 0 {
		return nil
	}
	return &normalized
}

func normalizeTemplateVariants(variants []TemplateVariant, base Template) []TemplateVariant {
	if len(variants) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(variants))
	result := make([]TemplateVariant, 0, len(variants))
	for _, variant := range variants {
		game := strings.TrimSpace(variant.Game)
		if game == "" || len([]rune(game)) > 100 {
			continue
		}
		key := strings.ToLower(game)
		if seen[key] {
			continue
		}
		seen[key] = true
		template := normalizeTemplate(variant.Template)
		// Variants inherit base mention toggles and can never widen pings.
		template.PingStreamer = cloneBoolPointer(base.PingStreamer)
		template.PingRoles = cloneBoolPointer(base.PingRoles)
		template.AllowEveryone = base.AllowEveryone
		result = append(result, TemplateVariant{Game: game, Template: template})
		if len(result) >= 25 {
			break
		}
	}
	return result
}

func cloneBoolPointer(value *bool) *bool {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func normalizeReminderTemplate(template *Template, minutes int) *Template {
	if template == nil {
		if minutes > 0 {
			value := defaultReminderTemplate()
			return &value
		}
		return nil
	}
	normalized := normalizeTemplate(*template)
	return &normalized
}

func normalizeRemindedSegments(values []string) []string {
	seen := make(map[string]bool, len(values))
	var result []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	if len(result) > 50 {
		result = result[len(result)-50:]
	}
	return result
}

func normalizeEndedRecord(record *EndedRecord) *EndedRecord {
	if record == nil {
		return nil
	}
	record.MessageID = strings.TrimSpace(record.MessageID)
	record.WebhookURL = strings.TrimSpace(record.WebhookURL)
	record.WebhookURLSecretID = strings.TrimSpace(record.WebhookURLSecretID)
	record.ThreadID = strings.TrimSpace(record.ThreadID)
	record.StreamID = strings.TrimSpace(record.StreamID)
	record.Title = strings.TrimSpace(record.Title)
	record.Game = strings.TrimSpace(record.Game)
	record.StartedAt = strings.TrimSpace(record.StartedAt)
	record.EndedAt = strings.TrimSpace(record.EndedAt)
	record.ExpiresAt = strings.TrimSpace(record.ExpiresAt)
	record.LastAttemptAt = strings.TrimSpace(record.LastAttemptAt)
	if record.MessageID == "" && !record.VODPending && record.ExpiresAt == "" {
		return nil
	}
	if !isCleanupMode(record.Mode) {
		record.Mode = cleanupDelete
	}
	if record.Attempts < 0 {
		record.Attempts = 0
	}
	return record
}

func normalizeRouteOverride(destination *Destination) {
	if destination.Filters != nil {
		filters := normalizeStreamFilters(*destination.Filters)
		destination.Filters = &filters
	}
	if threadID, err := normalizeThreadID(destination.ThreadID); err == nil {
		destination.ThreadID = threadID
	} else {
		destination.ThreadID = ""
	}
	if threadName, err := normalizeThreadName(destination.ThreadName); err == nil {
		destination.ThreadName = threadName
	} else {
		destination.ThreadName = ""
	}
	if username, avatar, err := normalizeWebhookIdentity(destination.Username, destination.AvatarURL); err == nil {
		destination.Username, destination.AvatarURL = username, avatar
	} else {
		destination.Username, destination.AvatarURL = "", ""
	}
	if destination.Buttons != nil {
		if buttons, err := normalizeButtons(destination.Buttons); err == nil {
			destination.Buttons = buttons
		} else {
			destination.Buttons = nil
		}
	}
	if destination.Cleanup != nil {
		cleanup := normalizeCleanupSettings(*destination.Cleanup)
		if cleanup.Mode == cleanupOff && cleanup.Template == nil && cleanup.ExpireAfterSeconds == 0 && !cleanup.BackfillVOD {
			destination.Cleanup = nil
		} else {
			destination.Cleanup = &cleanup
		}
	}
	destination.Ended = normalizeEndedRecord(destination.Ended)
}

func cloneEndedRecord(record *EndedRecord) *EndedRecord {
	if record == nil {
		return nil
	}
	clone := *record
	return &clone
}

func cloneMentionRules(rules *MentionRules) *MentionRules {
	if rules == nil {
		return nil
	}
	clone := *rules
	clone.Games = append([]string(nil), rules.Games...)
	return &clone
}

func cloneTemplateVariants(variants []TemplateVariant) []TemplateVariant {
	if len(variants) == 0 {
		return nil
	}
	clone := make([]TemplateVariant, len(variants))
	for i, variant := range variants {
		clone[i] = TemplateVariant{Game: variant.Game, Template: cloneTemplate(variant.Template)}
	}
	return clone
}

func cloneOpsAlerts(ops *OpsAlerts) *OpsAlerts {
	if ops == nil {
		return nil
	}
	clone := *ops
	return &clone
}
