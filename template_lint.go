package main

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	lintSeverityError   = "error"
	lintSeverityWarning = "warning"

	lintChannelContentLimit   = 2000
	lintEmbedDescriptionLimit = 4096
	lintEmbedTotalLimit       = 6000
	lintFieldsLimit           = 25
	lintFieldNameLimit        = 256
	lintFieldValueLimit       = 1024
	lintFooterLimit           = 2048
	lintEmbedTitleLimit       = 256
	lintEmbedValidationCap    = 5600
	lintStaticTextWarning     = 1000
)

// LintIssue is one template or destination preflight finding. Severity is
// "error" for something Discord or the app will reject, or "warning" for a
// value that is valid but likely to be cut off or behave unexpectedly.
type LintIssue struct {
	Severity string `json:"severity"`
	Field    string `json:"field"`
	Message  string `json:"message"`
}

func newLintIssue(severity, field, message string) LintIssue {
	return LintIssue{Severity: severity, Field: field, Message: message}
}

func prefixedIssues(issues []LintIssue, prefix string) []LintIssue {
	if len(issues) == 0 {
		return nil
	}
	result := make([]LintIssue, len(issues))
	for i, issue := range issues {
		issue.Field = prefix + issue.Field
		result[i] = issue
	}
	return result
}

// LintTemplate checks a template for placeholders, lengths, colors, and
// mention behavior without modifying the template.
func LintTemplate(t Template, now time.Time) []LintIssue {
	if now.IsZero() {
		now = time.Now()
	}
	var issues []LintIssue

	// Color: an absent color falls back to the default, anything else must be
	// a valid six-digit hex value.
	if value := strings.TrimSpace(t.Color); value != "" {
		if _, err := parseHexColor(value); err != nil {
			issues = append(issues, newLintIssue(lintSeverityError, "color", err.Error()+"."))
		}
	}

	// Placeholder syntax and unknown placeholders in every rendered field.
	issues = append(issues, lintTemplatePlaceholders(t)...)

	// Empty message: nothing visible beyond theme/mention settings.
	if strings.TrimSpace(t.Content) == "" &&
		strings.TrimSpace(t.EmbedTitle) == "" &&
		strings.TrimSpace(t.EmbedDescription) == "" &&
		len(normalizeCustomFields(t.CustomFields)) == 0 {
		issues = append(issues, newLintIssue(lintSeverityError, "content", "add some message content or embed text"))
	}

	// Length limits and approaching-limit warnings.
	if count := utf8.RuneCountInString(t.Content); count > lintChannelContentLimit {
		issues = append(issues, newLintIssue(lintSeverityError, "content", "message content is over Discord's 2,000 character limit"))
	} else if approachingLimit(count, lintChannelContentLimit) {
		issues = append(issues, newLintIssue(lintSeverityWarning, "content", "message content is approaching Discord's 2,000 character limit"))
	}
	if count := utf8.RuneCountInString(t.EmbedTitle); count > lintEmbedTitleLimit {
		issues = append(issues, newLintIssue(lintSeverityError, "embed_title", "embed title is over Discord's 256 character limit"))
	} else if approachingLimit(count, lintEmbedTitleLimit) {
		issues = append(issues, newLintIssue(lintSeverityWarning, "embed_title", "embed title is approaching Discord's 256 character limit"))
	}
	if count := utf8.RuneCountInString(t.EmbedDescription); count > lintEmbedDescriptionLimit {
		issues = append(issues, newLintIssue(lintSeverityError, "embed_description", "embed description is over Discord's 4,096 character limit"))
	} else if approachingLimit(count, lintEmbedDescriptionLimit) {
		issues = append(issues, newLintIssue(lintSeverityWarning, "embed_description", "embed description is approaching Discord's 4,096 character limit"))
	}
	if count := utf8.RuneCountInString(t.Footer); count > lintFooterLimit {
		issues = append(issues, newLintIssue(lintSeverityError, "footer", "footer is over Discord's 2,048 character limit"))
	} else if approachingLimit(count, lintFooterLimit) {
		issues = append(issues, newLintIssue(lintSeverityWarning, "footer", "footer is approaching Discord's 2,048 character limit"))
	}

	// Custom fields: the app supports ten, Discord allows twenty-five.
	if len(t.CustomFields) > maxCustomFields {
		issues = append(issues, newLintIssue(lintSeverityError, "custom_fields", fmt.Sprintf("add at most %d custom fields", maxCustomFields)))
	} else if approachingLimit(len(t.CustomFields), lintFieldsLimit) {
		issues = append(issues, newLintIssue(lintSeverityWarning, "custom_fields", fmt.Sprintf("the embed has %d fields; Discord allows %d", len(t.CustomFields), lintFieldsLimit)))
	}
	for index, field := range t.CustomFields {
		prefix := fmt.Sprintf("custom_fields[%d].", index)
		if count := utf8.RuneCountInString(field.Name); count > lintFieldNameLimit {
			issues = append(issues, newLintIssue(lintSeverityError, prefix+"name", "custom field names must be 256 characters or fewer"))
		} else if approachingLimit(count, lintFieldNameLimit) {
			issues = append(issues, newLintIssue(lintSeverityWarning, prefix+"name", "custom field name is approaching Discord's 256 character limit"))
		}
		if count := utf8.RuneCountInString(field.Value); count > lintFieldValueLimit {
			issues = append(issues, newLintIssue(lintSeverityError, prefix+"value", "custom field values must be 1,024 characters or fewer"))
		} else if approachingLimit(count, lintFieldValueLimit) {
			issues = append(issues, newLintIssue(lintSeverityWarning, prefix+"value", "custom field value is approaching Discord's 1,024 character limit"))
		}
	}

	embedLength := utf8.RuneCountInString(t.EmbedTitle) + utf8.RuneCountInString(t.EmbedDescription) + utf8.RuneCountInString(t.Footer)
	for _, field := range t.CustomFields {
		embedLength += utf8.RuneCountInString(field.Name) + utf8.RuneCountInString(field.Value)
	}
	switch {
	case embedLength > lintEmbedValidationCap:
		issues = append(issues, newLintIssue(lintSeverityError, "embed", "the embed text is too long for Discord"))
	case approachingLimit(embedLength, lintEmbedTotalLimit):
		issues = append(issues, newLintIssue(lintSeverityWarning, "embed", "the embed text is approaching Discord's 6,000 character limit"))
	}

	// A literal @everyone/@here only pings when the template allows everyone.
	if !t.AllowEveryone {
		for _, text := range []string{t.Content, t.EmbedTitle, t.EmbedDescription, t.Footer} {
			if containsEveryoneMention(text) {
				issues = append(issues, newLintIssue(lintSeverityWarning, "content", "contains @everyone or @here, but everyone mentions are disabled for this template, so it will not ping"))
				break
			}
		}
	}
	// Very long static text is hard to read in Discord and may be clipped.
	if static := stripPlaceholders(t.Content); utf8.RuneCountInString(static) > lintStaticTextWarning {
		issues = append(issues, newLintIssue(lintSeverityWarning, "content", "message content has very long static text"))
	}
	if static := stripPlaceholders(t.EmbedDescription); utf8.RuneCountInString(static) > lintStaticTextWarning {
		issues = append(issues, newLintIssue(lintSeverityWarning, "embed_description", "embed description has very long static text"))
	}

	return issues
}

// LintWebhook lints the destination's base template, per-game variants, ended
// template, buttons, and thread name.
func LintWebhook(w Webhook) []LintIssue {
	now := time.Now()
	var issues []LintIssue
	issues = append(issues, LintTemplate(w.Template, now)...)

	for index, variant := range w.TemplateVariants {
		game := strings.TrimSpace(variant.Game)
		prefix := fmt.Sprintf("variants[%d].", index)
		if game == "" {
			issues = append(issues, newLintIssue(lintSeverityError, prefix+"game", "a template variant needs a game name"))
		} else {
			prefix = "variants[" + game + "]."
		}
		issues = append(issues, prefixedIssues(LintTemplate(variant.Template, now), prefix)...)
	}

	if len(w.Buttons) > maxWebhookButtons {
		issues = append(issues, newLintIssue(lintSeverityError, "buttons", fmt.Sprintf("add at most %d link buttons per destination", maxWebhookButtons)))
	}
	for index, button := range w.Buttons {
		prefix := fmt.Sprintf("buttons[%d].", index)
		if label := strings.TrimSpace(button.Label); label == "" {
			issues = append(issues, newLintIssue(lintSeverityError, prefix+"label", "add a label for each button"))
		} else if count := utf8.RuneCountInString(label); count > maxButtonLabel {
			issues = append(issues, newLintIssue(lintSeverityError, prefix+"label", fmt.Sprintf("button labels must be %d characters or fewer", maxButtonLabel)))
		} else if approachingLimit(count, maxButtonLabel) {
			issues = append(issues, newLintIssue(lintSeverityWarning, prefix+"label", "button label is approaching Discord's 80 character limit"))
		}
		if strings.TrimSpace(button.URL) == "" {
			issues = append(issues, newLintIssue(lintSeverityError, prefix+"url", "add a URL for each button"))
		}
		issues = append(issues, lintTextPlaceholders(button.Label, prefix+"label")...)
		issues = append(issues, lintTextPlaceholders(button.URL, prefix+"url")...)
	}

	if strings.TrimSpace(w.ThreadName) != "" {
		issues = append(issues, lintTextPlaceholders(w.ThreadName, "thread_name")...)
		if utf8.RuneCountInString(strings.TrimSpace(w.ThreadName)) > maxForumThreadNameLength {
			issues = append(issues, newLintIssue(lintSeverityWarning, "thread_name", "forum thread name template is over Discord's 100 character limit"))
		}
	}

	cleanup := normalizeCleanupSettings(w.Cleanup)
	if cleanup.Template != nil {
		issues = append(issues, prefixedIssues(LintTemplate(*cleanup.Template, now), "cleanup.")...)
	}
	if w.Cleanup.BackfillVOD && cleanup.Mode != cleanupEdit && cleanup.Mode != cleanupPost {
		issues = append(issues, newLintIssue(lintSeverityWarning, "cleanup.backfill_vod", "VOD backfill only applies when cleanup edits or posts the ended message"))
	}
	if w.Cleanup.ExpireAfterSeconds > 0 && cleanup.Mode != cleanupEdit && cleanup.Mode != cleanupPost {
		issues = append(issues, newLintIssue(lintSeverityWarning, "cleanup.expire_after_seconds", "auto-expiry only applies when cleanup edits or posts the ended message"))
	}

	return issues
}

// lintTemplatePlaceholders checks all placeholder-bearing fields of a template.
func lintTemplatePlaceholders(t Template) []LintIssue {
	var issues []LintIssue
	fields := []struct {
		name string
		text string
	}{
		{"content", t.Content},
		{"embed_title", t.EmbedTitle},
		{"embed_description", t.EmbedDescription},
		{"footer", t.Footer},
	}
	for _, field := range fields {
		issues = append(issues, lintTextPlaceholders(field.text, field.name)...)
	}
	for index, custom := range t.CustomFields {
		issues = append(issues, lintTextPlaceholders(custom.Name, fmt.Sprintf("custom_fields[%d].name", index))...)
		issues = append(issues, lintTextPlaceholders(custom.Value, fmt.Sprintf("custom_fields[%d].value", index))...)
	}
	return issues
}

func lintTextPlaceholders(text, field string) []LintIssue {
	if text == "" {
		return nil
	}
	var issues []LintIssue
	seen := map[string]bool{}
	report := func(severity, message string) {
		key := severity + "|" + message
		if seen[key] {
			return
		}
		seen[key] = true
		issues = append(issues, newLintIssue(severity, field, message))
	}
	for _, token := range unknownPlaceholders(text) {
		report(lintSeverityError, "unknown placeholder "+token)
	}
	// Walk the text so unbalanced or malformed tokens are reported even
	// though the rendering regex would leave them as literal characters.
	depth := 0
	start := -1
	for index, r := range text {
		switch r {
		case '{':
			if depth > 0 {
				report(lintSeverityError, "unbalanced braces in placeholder")
			}
			depth = 1
			start = index
		case '}':
			if depth == 0 {
				report(lintSeverityError, "unbalanced '}' without a matching '{'")
				continue
			}
			raw := text[start : index+1]
			depth = 0
			start = -1
			match := placeholderPattern.FindStringSubmatch(raw)
			if len(match) == 0 {
				report(lintSeverityError, fmt.Sprintf("malformed placeholder %s", raw))
				continue
			}
			if strings.Contains(raw, "|") && strings.TrimSpace(match[2]) == "" {
				report(lintSeverityWarning, fmt.Sprintf("placeholder %s has an empty fallback", raw))
			}
		}
	}
	if depth > 0 {
		report(lintSeverityError, "unbalanced '{' without a matching '}'")
	}
	return issues
}

func approachingLimit(count, limit int) bool {
	if limit <= 0 {
		return false
	}
	return count*10 > limit*9
}

func containsEveryoneMention(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "@everyone") || strings.Contains(lower, "@here")
}

func stripPlaceholders(text string) string {
	return placeholderPattern.ReplaceAllString(text, "")
}

func templateUsesPlaceholder(template Template, name string) bool {
	for _, text := range templatePlaceholderTexts(template) {
		if placeholderNameUsed(text, name) {
			return true
		}
	}
	return false
}

func templatePlaceholderTexts(template Template) []string {
	texts := []string{template.Content, template.EmbedTitle, template.EmbedDescription, template.Footer}
	for _, field := range template.CustomFields {
		texts = append(texts, field.Name, field.Value)
	}
	return texts
}

func placeholderNameUsed(text, name string) bool {
	for _, match := range placeholderPattern.FindAllStringSubmatch(text, -1) {
		if len(match) > 1 && match[1] == name {
			return true
		}
	}
	return false
}
