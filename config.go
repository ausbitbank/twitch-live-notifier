package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Config struct {
	Version  int       `json:"version"`
	Channels []Channel `json:"channels"`
	Webhooks []Webhook `json:"webhooks"`
	Settings Settings  `json:"settings"`
}

type Channel struct {
	ID           string        `json:"id"`
	Login        string        `json:"login"`
	DisplayName  string        `json:"display_name"`
	AvatarURL    string        `json:"avatar_url,omitempty"`
	BannerURL    string        `json:"banner_url,omitempty"`
	DiscordID    string        `json:"discord_id,omitempty"`
	Enabled      bool          `json:"enabled"`
	Destinations []Destination `json:"destinations"`
	Filters      StreamFilters `json:"filters"`
	Groups       []string      `json:"groups,omitempty"`

	LastAlertAt       string `json:"last_alert_at,omitempty"`
	LastAlertDate     string `json:"last_alert_date,omitempty"`
	LastAlertStreamID string `json:"last_alert_stream_id,omitempty"`

	LastSeenBroadcastID string `json:"last_seen_broadcast_id,omitempty"`
	LastPingDate        string `json:"last_ping_date,omitempty"`
	LastPingAt          string `json:"last_ping_at,omitempty"`
}

// StreamFilters controls whether a live stream becomes a Discord alert. Rules are
// evaluated in the user's local timezone. Excludes always win over includes.
type StreamFilters struct {
	IncludeGames     []string `json:"include_games,omitempty"`
	ExcludeGames     []string `json:"exclude_games,omitempty"`
	IncludeTitles    []string `json:"include_titles,omitempty"`
	ExcludeTitles    []string `json:"exclude_titles,omitempty"`
	MinViewers       int      `json:"min_viewers,omitempty"`
	QuietStart       string   `json:"quiet_start,omitempty"`
	QuietEnd         string   `json:"quiet_end,omitempty"`
	AllowedDays      []int    `json:"allowed_days,omitempty"`
	CooldownMinutes  int      `json:"cooldown_minutes,omitempty"`
	FirstStreamOfDay bool     `json:"first_stream_of_day,omitempty"`
	DelayMinutes     int      `json:"delay_minutes,omitempty"`
}

type Destination struct {
	WebhookID    string       `json:"webhook_id"`
	LastStreamID string       `json:"last_stream_id,omitempty"`
	LastPostedAt string       `json:"last_posted_at,omitempty"`
	RetryUntil   string       `json:"retry_until,omitempty"`
	Template     *Template    `json:"template,omitempty"`
	LiveMessage  *LiveMessage `json:"live_message,omitempty"`

	// Route-level overrides and rules. Nil/empty values inherit the destination
	// webhook settings; Filters is applied in addition to the channel filters.
	Filters    *StreamFilters   `json:"filters,omitempty"`
	ThreadID   string           `json:"thread_id,omitempty"`
	ThreadName string           `json:"thread_name,omitempty"`
	Username   string           `json:"username,omitempty"`
	AvatarURL  string           `json:"avatar_url,omitempty"`
	Buttons    []TemplateButton `json:"buttons,omitempty"`
	Cleanup    *CleanupSettings `json:"cleanup,omitempty"`
	Ended      *EndedRecord     `json:"ended,omitempty"`
}

// EndedRecord tracks a stream-end message that still needs a VOD backfill or
// is waiting for its expiry timer.
type EndedRecord struct {
	MessageID          string      `json:"message_id,omitempty"`
	WebhookURL         string      `json:"webhook_url,omitempty"`
	WebhookURLSecretID string      `json:"webhook_url_secret_id,omitempty"`
	ThreadID           string      `json:"thread_id,omitempty"`
	StreamID           string      `json:"stream_id,omitempty"`
	Title              string      `json:"title,omitempty"`
	Game               string      `json:"game,omitempty"`
	StartedAt          string      `json:"started_at,omitempty"`
	EndedAt            string      `json:"ended_at,omitempty"`
	ExpiresAt          string      `json:"expires_at,omitempty"`
	Mode               CleanupMode `json:"mode,omitempty"`
	VODPending         bool        `json:"vod_pending,omitempty"`
	Attempts           int         `json:"attempts,omitempty"`
	LastAttemptAt      string      `json:"last_attempt_at,omitempty"`
}

// LiveMessage records the Discord message posted for a stream on one route so
// later checks can edit it, or delete/replace it when the stream ends. The
// webhook URL is stored with the message because a destination's URL can be
// changed later, and edits must still target the original post.
type LiveMessage struct {
	MessageID          string `json:"message_id"`
	WebhookURL         string `json:"webhook_url,omitempty"`
	WebhookURLSecretID string `json:"webhook_url_secret_id,omitempty"`
	ThreadID           string `json:"thread_id,omitempty"`
	StreamID           string `json:"stream_id,omitempty"`
	Title              string `json:"title,omitempty"`
	Game               string `json:"game,omitempty"`
	VODURL             string `json:"vod_url,omitempty"`
	StartedAt          string `json:"started_at,omitempty"`
	PostedAt           string `json:"posted_at,omitempty"`
	LastEditedAt       string `json:"last_edited_at,omitempty"`
	MilestonesSent     []int  `json:"milestones_sent,omitempty"`
}

// CleanupMode is the stream-end action for a stored live message.
type CleanupMode string

const (
	cleanupOff       CleanupMode = ""
	cleanupDelete    CleanupMode = "delete"
	cleanupEdit      CleanupMode = "edit"
	cleanupPost      CleanupMode = "post"
	cleanupAliasOff  CleanupMode = "off"
	cleanupAliasNone CleanupMode = "none"
)

// isCleanupMode reports whether a value names a supported cleanup mode,
// including the legacy off/none aliases.
func isCleanupMode(mode CleanupMode) bool {
	switch mode {
	case cleanupOff, cleanupDelete, cleanupEdit, cleanupPost, cleanupAliasOff, cleanupAliasNone:
		return true
	default:
		return false
	}
}

// CleanupSettings controls what happens to the stored live message when a
// stream ends.
type CleanupSettings struct {
	Mode               CleanupMode `json:"mode,omitempty"`
	Template           *Template   `json:"template,omitempty"`
	ExpireAfterSeconds int         `json:"expire_after_seconds,omitempty"`
	BackfillVOD        bool        `json:"backfill_vod,omitempty"`
}

// MentionRules controls when a destination webhook may ping people.
type MentionRules struct {
	// Policy is "", "always", "none", or "first_of_day". Empty keeps the
	// legacy template PingStreamer/PingRoles toggles.
	Policy          string   `json:"policy,omitempty"`
	Games           []string `json:"games,omitempty"`
	CooldownMinutes int      `json:"cooldown_minutes,omitempty"`
}

// TemplateVariant selects an alternate template for a matching game.
type TemplateVariant struct {
	Game     string   `json:"game"`
	Template Template `json:"template"`
}

const (
	minLiveUpdateSeconds = 60
	maxLiveUpdateSeconds = 3600
	maxWebhookButtons    = 5
	maxButtonLabel       = 80
)

// TemplateButton is a link button attached to a webhook message. Labels and
// URLs may contain the normal message placeholders.
type TemplateButton struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Webhook struct {
	ID          string           `json:"id"`
	Label       string           `json:"label"`
	URL         string           `json:"url"`
	URLSecretID string           `json:"url_secret_id,omitempty"`
	URLRedacted bool             `json:"url_redacted,omitempty"`
	Enabled     bool             `json:"enabled"`
	RoleIDs     []string         `json:"role_ids,omitempty"`
	Template    Template         `json:"template"`
	Username    string           `json:"username,omitempty"`
	AvatarURL   string           `json:"avatar_url,omitempty"`
	ThreadID    string           `json:"thread_id,omitempty"`
	Buttons     []TemplateButton `json:"buttons,omitempty"`

	UpdateSeconds int             `json:"update_seconds,omitempty"`
	Cleanup       CleanupSettings `json:"cleanup,omitempty"`

	ThreadName       string            `json:"thread_name,omitempty"`
	MentionRules     *MentionRules     `json:"mention_rules,omitempty"`
	TemplateVariants []TemplateVariant `json:"template_variants,omitempty"`
	ViewerMilestones []int             `json:"viewer_milestones,omitempty"`
	UpdateOnChange   bool              `json:"update_on_change,omitempty"`
	ReminderMinutes  int               `json:"reminder_minutes,omitempty"`
	ReminderTemplate *Template         `json:"reminder_template,omitempty"`
	RemindedSegments []string          `json:"reminded_segments,omitempty"`

	LastError           string `json:"last_error,omitempty"`
	LastErrorAt         string `json:"last_error_at,omitempty"`
	LastSuccessAt       string `json:"last_success_at,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures,omitempty"`
	Invalid             bool   `json:"invalid,omitempty"`
}

type Template struct {
	Content          string          `json:"content"`
	EmbedTitle       string          `json:"embed_title"`
	EmbedDescription string          `json:"embed_description"`
	Footer           string          `json:"footer"`
	Color            string          `json:"color"`
	ShowAuthor       bool            `json:"show_author"`
	ShowImage        bool            `json:"show_image"`
	ShowGame         bool            `json:"show_game"`
	ShowViewers      bool            `json:"show_viewers"`
	ShowLiveSince    bool            `json:"show_live_since"`
	PingStreamer     *bool           `json:"ping_streamer,omitempty"`
	PingRoles        *bool           `json:"ping_roles,omitempty"`
	AllowEveryone    bool            `json:"allow_everyone,omitempty"`
	CustomFields     []TemplateField `json:"custom_fields,omitempty"`
	FieldOrder       []string        `json:"field_order,omitempty"`
}

type TemplateField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// Theme is the dashboard appearance preference.
type Theme string

const (
	themeDark   Theme = "dark"
	themeLight  Theme = "light"
	themeSystem Theme = "system"
)

type Settings struct {
	PollSeconds        int        `json:"poll_seconds"`
	StartAtLogin       bool       `json:"start_at_login"`
	Paused             bool       `json:"paused"`
	Theme              Theme      `json:"theme"`
	DisableUpdateCheck bool       `json:"disable_update_check,omitempty"`
	DashboardTokenHash string     `json:"dashboard_token_hash,omitempty"`
	Language           string     `json:"language,omitempty"`
	CatchUpMissed      string     `json:"catch_up_missed,omitempty"`
	OpsAlerts          *OpsAlerts `json:"ops_alerts,omitempty"`
	TrustedProxies     []string   `json:"trusted_proxies,omitempty"`
}

// OpsAlerts configures optional operational alerts (watchdog) and a heartbeat
// URL. WebhookURL is stored through the secret store when set.
type OpsAlerts struct {
	WebhookURL         string `json:"webhook_url,omitempty"`
	WebhookURLSecretID string `json:"webhook_url_secret_id,omitempty"`
	CooldownMinutes    int    `json:"cooldown_minutes,omitempty"`
	FailureThreshold   int    `json:"failure_threshold,omitempty"`
	NotifyInvalid      bool   `json:"notify_invalid,omitempty"`
	HeartbeatURL       string `json:"heartbeat_url,omitempty"`
}

// WebhookInput is the validated user-editable shape of a destination. It keeps
// the HTTP handlers free of the growing list of individual webhook fields.
type WebhookInput struct {
	Label            string
	URL              string
	RoleIDs          []string
	Enabled          bool
	Template         Template
	Username         string
	AvatarURL        string
	ThreadID         string
	Buttons          []TemplateButton
	UpdateSeconds    int
	Cleanup          CleanupSettings
	ThreadName       string
	MentionRules     *MentionRules
	TemplateVariants []TemplateVariant
	ViewerMilestones []int
	UpdateOnChange   bool
	ReminderMinutes  int
	ReminderTemplate *Template
}

var (
	twitchLoginPattern   = regexp.MustCompile(`^[A-Za-z0-9_]{1,25}$`)
	webhookTokenPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{10,}$`)
	discordIDPattern     = regexp.MustCompile(`^\d{17,20}$`)
	discordMentionRE     = regexp.MustCompile(`^<@!?(\d{17,20})>$`)
	discordRoleMentionRE = regexp.MustCompile(`^<@&(\d{17,20})>$`)
	discordUserURLRE     = regexp.MustCompile(`(?i)^https?://(?:www\.)?discord(?:app)?\.com/users/(\d{17,20})/?$`)
	discordWebhookHosts  = map[string]bool{
		"discord.com":        true,
		"discordapp.com":     true,
		"ptb.discord.com":    true,
		"canary.discord.com": true,
	}
)

func defaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("could not find your user settings folder: %w", err)
	}
	return filepath.Join(dir, configDirName, "config.json"), nil
}

type rawConfig struct {
	// Embedding Config keeps every shared top-level field decode-compatible;
	// Settings stays a pointer here so a missing settings block is detectable.
	Config
	Settings *Settings `json:"settings"`

	// Version 1 fields.
	TwitchLogin          string `json:"twitch_login"`
	DiscordWebhook       string `json:"discord_webhook"`
	LastNotifiedStreamID string `json:"last_notified_stream_id"`
	LastNotifiedAt       string `json:"last_notified_at"`
}

func loadConfig(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, errors.New("settings path is empty")
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultConfig(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("could not read settings: %w", err)
	}

	var raw rawConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return Config{}, errors.New("the settings file is not valid JSON")
	}

	cfg := raw.Config
	if raw.Settings != nil {
		cfg.Settings = *raw.Settings
	}
	migrateLegacyConfig(&cfg, raw)
	resolveConfigSecrets(&cfg, filepath.Dir(path))
	normalizeConfig(&cfg)
	return cfg, nil
}

func migrateLegacyConfig(cfg *Config, raw rawConfig) {
	if raw.Version > 1 {
		return
	}
	if len(cfg.Channels) > 0 || len(cfg.Webhooks) > 0 {
		return
	}
	if strings.TrimSpace(raw.TwitchLogin) == "" && strings.TrimSpace(raw.DiscordWebhook) == "" {
		return
	}

	channelID := newID()
	webhookID := newID()
	login := strings.ToLower(strings.TrimSpace(raw.TwitchLogin))
	if normalized, err := normalizeTwitchLogin(raw.TwitchLogin); err == nil {
		login = normalized
	}
	webhookURL := strings.TrimSpace(raw.DiscordWebhook)
	if normalized, err := normalizeWebhookURL(webhookURL); err == nil {
		webhookURL = normalized
	}

	cfg.Channels = []Channel{{
		ID:          channelID,
		Login:       login,
		DisplayName: login,
		Enabled:     true,
		Destinations: []Destination{{
			WebhookID:    webhookID,
			LastStreamID: raw.LastNotifiedStreamID,
			LastPostedAt: raw.LastNotifiedAt,
		}},
	}}
	cfg.Webhooks = []Webhook{{
		ID:       webhookID,
		Label:    "Discord",
		URL:      webhookURL,
		Enabled:  true,
		Template: defaultTemplate(),
	}}
	cfg.Version = configVersion
	cfg.Settings = defaultSettings()
}

func saveConfig(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("settings path is empty")
	}
	normalizeConfig(&cfg)
	cfg = protectConfigSecrets(cfg, filepath.Dir(path))

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return errors.New("could not encode settings")
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("could not create the settings folder: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("could not write the settings file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("could not save the settings file: %w", err)
	}
	return nil
}

// newDashboardToken returns a high-entropy token for an automatically secured
// non-loopback dashboard.
func newDashboardToken() string {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return newID()
	}
	return hex.EncodeToString(bytes[:])
}

func newID() string {
	var bytes [8]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return hex.EncodeToString(bytes[:])
}
