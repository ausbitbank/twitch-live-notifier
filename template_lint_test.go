package main

import (
	"strings"
	"testing"
	"time"
)

func bt2HasIssue(issues []LintIssue, severity, fieldPart, messagePart string) bool {
	for _, issue := range issues {
		if issue.Severity != severity {
			continue
		}
		if fieldPart != "" && !strings.Contains(issue.Field, fieldPart) {
			continue
		}
		if messagePart != "" && !strings.Contains(issue.Message, messagePart) {
			continue
		}
		return true
	}
	return false
}

func bt2BaseLintTemplate() Template {
	template := defaultTemplate()
	template.Content = "Hello there"
	template.Color = "#9146FF"
	return template
}

func TestTemplateLintCases(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.Local)
	cases := []struct {
		name      string
		template  Template
		severity  string
		field     string
		message   string
		wantClean bool
	}{
		{name: "clean template", template: defaultTemplate(), wantClean: true},
		{
			name:     "unknown placeholder",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Content = "{streamer} {mystery}"; return tpl }(),
			severity: lintSeverityError, field: "content", message: "unknown placeholder {mystery}",
		},
		{
			name:     "unclosed brace",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Content = "{title"; return tpl }(),
			severity: lintSeverityError, field: "content", message: "unbalanced '{'",
		},
		{
			name:     "stray closing brace",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Content = "title}"; return tpl }(),
			severity: lintSeverityError, field: "content", message: "unbalanced '}'",
		},
		{
			name:     "empty fallback",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Content = "{game|}"; return tpl }(),
			severity: lintSeverityWarning, field: "content", message: "empty fallback",
		},
		{
			name:     "invalid color",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Color = "purple"; return tpl }(),
			severity: lintSeverityError, field: "color",
		},
		{
			name:     "empty message",
			template: Template{Color: "#9146FF"},
			severity: lintSeverityError, field: "content", message: "add some message",
		},
		{
			name:     "content approaching limit",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Content = strings.Repeat("a", 1801); return tpl }(),
			severity: lintSeverityWarning, field: "content", message: "approaching Discord's 2,000",
		},
		{
			name:     "content over limit",
			template: func() Template { tpl := bt2BaseLintTemplate(); tpl.Content = strings.Repeat("a", 2001); return tpl }(),
			severity: lintSeverityError, field: "content", message: "over Discord's 2,000",
		},
		{
			name: "embed description approaching limit",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.EmbedDescription = strings.Repeat("d", 3687)
				return tpl
			}(),
			severity: lintSeverityWarning, field: "embed_description", message: "approaching Discord's 4,096",
		},
		{
			name: "embed description over limit",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.EmbedDescription = strings.Repeat("d", 4097)
				return tpl
			}(),
			severity: lintSeverityError, field: "embed_description", message: "over Discord's 4,096",
		},
		{
			name: "embed total approaching limit",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.EmbedDescription = strings.Repeat("d", 4000)
				tpl.Footer = strings.Repeat("f", 1500)
				return tpl
			}(),
			severity: lintSeverityWarning, field: "embed", message: "approaching Discord's 6,000",
		},
		{
			name: "embed total over validation cap",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.EmbedDescription = strings.Repeat("d", 4000)
				tpl.Footer = strings.Repeat("f", 1700)
				return tpl
			}(),
			severity: lintSeverityError, field: "embed", message: "too long for Discord",
		},
		{
			name: "field value approaching limit",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.CustomFields = []TemplateField{{Name: "Info", Value: strings.Repeat("v", 922)}}
				return tpl
			}(),
			severity: lintSeverityWarning, field: "custom_fields[0].value", message: "approaching Discord's 1,024",
		},
		{
			name: "field value over limit",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.CustomFields = []TemplateField{{Name: "Info", Value: strings.Repeat("v", 1025)}}
				return tpl
			}(),
			severity: lintSeverityError, field: "custom_fields[0].value", message: "1,024 characters",
		},
		{
			name: "everyone without allow setting",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.Content = "@everyone hello"
				return tpl
			}(),
			severity: lintSeverityWarning, field: "content", message: "everyone mentions are disabled",
		},
		{
			name: "long static text",
			template: func() Template {
				tpl := bt2BaseLintTemplate()
				tpl.Content = strings.Repeat("s", 1001)
				return tpl
			}(),
			severity: lintSeverityWarning, field: "content", message: "very long static text",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := LintTemplate(tc.template, now)
			if tc.wantClean {
				if len(issues) != 0 {
					t.Fatalf("clean template issues = %+v", issues)
				}
				return
			}
			if !bt2HasIssue(issues, tc.severity, tc.field, tc.message) {
				t.Fatalf("issues = %+v, want severity=%q field=%q message=%q", issues, tc.severity, tc.field, tc.message)
			}
		})
	}

	t.Run("allow everyone suppresses everyone warning", func(t *testing.T) {
		tpl := bt2BaseLintTemplate()
		tpl.Content = "@everyone hello"
		tpl.AllowEveryone = true
		for _, issue := range LintTemplate(tpl, now) {
			if strings.Contains(issue.Message, "everyone mentions are disabled") {
				t.Fatalf("unexpected everyone warning: %+v", issue)
			}
		}
	})
}

func TestTemplateLintWebhook(t *testing.T) {
	validButtons := make([]TemplateButton, 0, maxWebhookButtons+1)
	for index := 0; index <= maxWebhookButtons; index++ {
		validButtons = append(validButtons, TemplateButton{Label: "Watch", URL: "https://example.com/watch"})
	}

	t.Run("too many buttons", func(t *testing.T) {
		webhook := Webhook{Label: "Community", Template: bt2BaseLintTemplate(), Buttons: validButtons}
		if !bt2HasIssue(LintWebhook(webhook), lintSeverityError, "buttons", "at most") {
			t.Fatalf("issues = %+v", LintWebhook(webhook))
		}
	})

	t.Run("empty button fields", func(t *testing.T) {
		webhook := Webhook{Label: "Community", Template: bt2BaseLintTemplate(), Buttons: []TemplateButton{{}}}
		issues := LintWebhook(webhook)
		if !bt2HasIssue(issues, lintSeverityError, "buttons[0].label", "add a label") || !bt2HasIssue(issues, lintSeverityError, "buttons[0].url", "add a URL") {
			t.Fatalf("issues = %+v", issues)
		}
	})

	t.Run("button label limits", func(t *testing.T) {
		longLabel := strings.Repeat("L", maxButtonLabel+1)
		webhook := Webhook{Label: "Community", Template: bt2BaseLintTemplate(), Buttons: []TemplateButton{{Label: longLabel, URL: "https://example.com"}}}
		if !bt2HasIssue(LintWebhook(webhook), lintSeverityError, "buttons[0].label", "80 characters") {
			t.Fatalf("issues = %+v", LintWebhook(webhook))
		}
		webhook.Buttons[0].Label = strings.Repeat("L", 75)
		if !bt2HasIssue(LintWebhook(webhook), lintSeverityWarning, "buttons[0].label", "approaching Discord's 80") {
			t.Fatalf("issues = %+v", LintWebhook(webhook))
		}
	})

	t.Run("button placeholder lint", func(t *testing.T) {
		webhook := Webhook{Label: "Community", Template: bt2BaseLintTemplate(), Buttons: []TemplateButton{{Label: "Watch", URL: "https://example.com/{mystery}"}}}
		if !bt2HasIssue(LintWebhook(webhook), lintSeverityError, "buttons[0].url", "unknown placeholder {mystery}") {
			t.Fatalf("issues = %+v", LintWebhook(webhook))
		}
	})

	t.Run("thread name too long", func(t *testing.T) {
		webhook := Webhook{Label: "Community", Template: bt2BaseLintTemplate(), ThreadName: strings.Repeat("t", 101)}
		if !bt2HasIssue(LintWebhook(webhook), lintSeverityWarning, "thread_name", "100 character") {
			t.Fatalf("issues = %+v", LintWebhook(webhook))
		}
	})

	t.Run("variant and cleanup template lint", func(t *testing.T) {
		bad := bt2BaseLintTemplate()
		bad.Content = "{mystery}"
		webhook := Webhook{
			Label:            "Community",
			Template:         bt2BaseLintTemplate(),
			TemplateVariants: []TemplateVariant{{Game: "Just Chatting", Template: bad}},
			Cleanup: CleanupSettings{
				Mode:        cleanupEdit,
				Template:    &bad,
				BackfillVOD: true,
			},
		}
		issues := LintWebhook(webhook)
		if !bt2HasIssue(issues, lintSeverityError, "variants[Just Chatting].content", "unknown placeholder {mystery}") {
			t.Fatalf("issues = %+v", issues)
		}
		if !bt2HasIssue(issues, lintSeverityError, "cleanup.content", "unknown placeholder {mystery}") {
			t.Fatalf("issues = %+v", issues)
		}
	})

	t.Run("backfill without edit or post warns", func(t *testing.T) {
		webhook := Webhook{
			Label:    "Community",
			Template: bt2BaseLintTemplate(),
			Cleanup:  CleanupSettings{Mode: cleanupOff, BackfillVOD: true, ExpireAfterSeconds: 60},
		}
		issues := LintWebhook(webhook)
		if !bt2HasIssue(issues, lintSeverityWarning, "cleanup.backfill_vod", "edit") {
			t.Fatalf("issues = %+v", issues)
		}
		if !bt2HasIssue(issues, lintSeverityWarning, "cleanup.expire_after_seconds", "edit") {
			t.Fatalf("issues = %+v", issues)
		}
	})
}

func TestPreviewExposesTemplateLintIssues(t *testing.T) {
	bt1NewMutableTwitch(t, bt1TwitchJSON(true, "319913347671", "Testing the live notifier", "Just Chatting", 42, ""))
	app := newTestApp(t)
	channel := bt1SetupChannel(t, app)

	tpl := defaultTemplate()
	tpl.Content = "{streamer} {mystery}"
	tpl.Color = "nothex"
	payload, unknown := app.Preview(tpl, channel.ID, "Community", nil)
	foundMystery := false
	for _, token := range unknown {
		if token == "{mystery}" {
			foundMystery = true
		}
	}
	if !foundMystery {
		t.Fatalf("unknown placeholders = %+v", unknown)
	}
	if !bt2HasIssue(payload.Issues, lintSeverityError, "content", "unknown placeholder {mystery}") {
		t.Fatalf("preview issues = %+v", payload.Issues)
	}
	if !bt2HasIssue(payload.Issues, lintSeverityError, "color", "") {
		t.Fatalf("preview color issue missing: %+v", payload.Issues)
	}

	badVariant := bt2BaseLintTemplate()
	badVariant.Content = "{nope}"
	webhook := Webhook{
		Label:            "Community",
		Template:         bt2BaseLintTemplate(),
		TemplateVariants: []TemplateVariant{{Game: "Music", Template: badVariant}},
		Buttons:          []TemplateButton{{Label: "Watch", URL: "https://example.com/{nope}"}},
	}
	payload, _ = app.PreviewWebhook(webhook, channel.ID, false)
	if !bt2HasIssue(payload.Issues, lintSeverityError, "variants[Music].content", "unknown placeholder {nope}") {
		t.Fatalf("variant issues missing: %+v", payload.Issues)
	}
	if !bt2HasIssue(payload.Issues, lintSeverityError, "buttons[0].url", "unknown placeholder {nope}") {
		t.Fatalf("button issues missing: %+v", payload.Issues)
	}
}
