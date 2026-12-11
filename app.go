package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type ChannelStatus struct {
	Live             bool   `json:"live"`
	Title            string `json:"title,omitempty"`
	Game             string `json:"game,omitempty"`
	Viewers          int    `json:"viewers"`
	Thumbnail        string `json:"thumbnail,omitempty"`
	StartedAt        string `json:"started_at,omitempty"`
	LastTitle        string `json:"last_title,omitempty"`
	LastGame         string `json:"last_game,omitempty"`
	LastStartedAt    string `json:"last_started_at,omitempty"`
	LastThumbnail    string `json:"last_thumbnail,omitempty"`
	LastChecked      string `json:"last_checked,omitempty"`
	Error            string `json:"error,omitempty"`
	FilterReason     string `json:"filter_reason,omitempty"`
	FilteredStreamID string `json:"filtered_stream_id,omitempty"`
}

type Activity struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Level   LogLevel  `json:"level"`
	Message string    `json:"message"`
}

type DashboardState struct {
	Version               string                   `json:"version"`
	Config                Config                   `json:"config"`
	Statuses              map[string]ChannelStatus `json:"statuses"`
	Activity              []Activity               `json:"activity"`
	Checking              bool                     `json:"checking"`
	LastCheck             string                   `json:"last_check,omitempty"`
	LastCheckSummary      CheckSummary             `json:"last_check_summary"`
	LastCheckError        string                   `json:"last_check_error,omitempty"`
	DataDir               string                   `json:"data_dir"`
	Platform              string                   `json:"platform"`
	StartAtLoginSupported bool                     `json:"start_at_login_supported"`
	Placeholders          []Placeholder            `json:"placeholders"`
	DefaultTemplate       Template                 `json:"default_template"`
	DefaultEndedTemplate  Template                 `json:"default_ended_template"`
	DashboardTokenSet     bool                     `json:"dashboard_token_set"`
	Update                UpdateStatus             `json:"update"`
	TwitchConnectEnabled  bool                     `json:"twitch_connect_enabled"`
	DeliverySummary       DeliverySummary          `json:"delivery_summary"`
}

type CheckSummary struct {
	Channels int
	Live     int
	Posted   int
	Errors   int
}

// defaultCheckTimeout prevents a huge live wave or a long rate-limit window
// from leaving a check running forever. A later scheduled check can continue.
const defaultCheckTimeout = 15 * time.Minute

type App struct {
	mu               sync.RWMutex
	cfg              Config
	configPath       string
	statuses         map[string]ChannelStatus
	activity         []Activity
	checking         bool
	lastCheck        time.Time
	lastCheckSummary CheckSummary
	lastCheckError   string
	startedAt        time.Time
	wake             chan struct{}
	ctx              context.Context
	cancel           context.CancelFunc
	onQuit           func()
	enableAutoCheck  bool
	updateStatus     UpdateStatus
	updates          *UpdateManager
	history          *deliveryLog
	discordLimiter   *discordRateLimiter

	twitchMu      sync.Mutex
	twitchImports map[string]*twitchImportSession
}

func NewApp(configPath string) (*App, error) {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return nil, err
	}
	normalizeConfig(&cfg)
	app := &App{
		cfg:             cfg,
		configPath:      configPath,
		statuses:        make(map[string]ChannelStatus),
		startedAt:       time.Now(),
		wake:            make(chan struct{}, 1),
		enableAutoCheck: true,
		twitchImports:   make(map[string]*twitchImportSession),
	}
	app.updates = NewUpdateManager(app.cachedUpdateStatus)
	app.history = newDeliveryLog(filepath.Dir(configPath))
	app.discordLimiter = newDiscordRateLimiter()
	return app, nil
}

// EnsureConfig writes the default config when no settings file exists yet.
// Startup paths call it explicitly so constructing an App stays side-effect
// free for read-only commands such as --doctor.
func (a *App) EnsureConfig() error {
	if _, err := os.Stat(a.configPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not check the settings file: %w", err)
	}
	a.mu.RLock()
	cfg := cloneConfig(a.cfg)
	a.mu.RUnlock()
	return saveConfig(a.configPath, cfg)
}

func (a *App) Start(ctx context.Context) {
	a.mu.Lock()
	a.ctx, a.cancel = context.WithCancel(ctx)
	cfg := a.cfg
	a.mu.Unlock()

	a.addActivity(deliveryLevelInfo, "Dashboard started.")
	if cfg.Settings.StartAtLogin {
		if err := setAutoStart(true); err != nil {
			a.addActivity(deliveryLevelError, "Could not update the Windows startup entry: "+err.Error())
		}
	}

	go a.monitorLoop()
	go a.updateLoop(a.ctx)
	go func() {
		select {
		case <-time.After(1500 * time.Millisecond):
			if !a.IsPaused() {
				_ = a.StartCheck()
			}
		case <-a.ctx.Done():
		}
	}()
}

func (a *App) Shutdown() {
	a.mu.Lock()
	cancel := a.cancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) monitorLoop() {
	a.mu.RLock()
	ctx := a.ctx
	a.mu.RUnlock()
	if ctx == nil {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		case <-time.After(a.pollInterval()):
			if !a.IsPaused() {
				_ = a.StartCheck()
			}
		}
	}
}

var (
	errCheckInProgress     = errors.New("a check is already running")
	errChannelNotFound     = errors.New("streamer not found")
	errDestinationNotFound = errors.New("destination not found")
)

// beginCheckLocked marks a check as running. The caller holds a.mu and must
// pair a successful call with finishCheck.
func (a *App) beginCheckLocked() error {
	if a.checking {
		return errCheckInProgress
	}
	a.checking = true
	return nil
}

func (a *App) beginCheck() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.beginCheckLocked()
}

// checkParentContext returns the app context. It is nil until Start has run.
func (a *App) checkParentContext() context.Context {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.ctx
}

// spawnCheck runs one check body in the background with the standard timeout,
// records the structured result, and always clears the checking flag.
func (a *App) spawnCheck(run func(context.Context) (CheckSummary, error)) {
	parent := a.checkParentContext()
	if parent == nil {
		// Start was never called; do not run an uncancellable check.
		a.finishCheck()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, defaultCheckTimeout)
		defer cancel()
		summary, err := run(ctx)
		a.recordCheckResult(summary, err)
		a.finishCheck()
	}()
}

func (a *App) recordCheckResult(summary CheckSummary, err error) {
	a.mu.Lock()
	a.lastCheckSummary = summary
	if err != nil {
		a.lastCheckError = err.Error()
	} else {
		a.lastCheckError = ""
	}
	a.mu.Unlock()
}

// StartCheck starts an asynchronous check. It returns an error when the app
// has not been started or another check is already running.
func (a *App) StartCheck() error {
	a.mu.Lock()
	if a.ctx == nil {
		a.mu.Unlock()
		return errors.New("the app has not started yet")
	}
	if err := a.beginCheckLocked(); err != nil {
		a.mu.Unlock()
		return err
	}
	a.mu.Unlock()
	a.spawnCheck(func(ctx context.Context) (CheckSummary, error) {
		return a.runCheck(ctx)
	})
	return nil
}

func (a *App) StartChannelCheck(id string) error {
	a.mu.Lock()
	if a.ctx == nil {
		a.mu.Unlock()
		return errors.New("the app has not started yet")
	}
	if err := a.beginCheckLocked(); err != nil {
		a.mu.Unlock()
		return err
	}
	index := a.channelIndexLocked(id)
	if index < 0 {
		a.checking = false
		a.mu.Unlock()
		return errChannelNotFound
	}
	channel := a.cfg.Channels[index]
	webhooks := append([]Webhook(nil), a.cfg.Webhooks...)
	a.mu.Unlock()

	a.spawnCheck(func(ctx context.Context) (CheckSummary, error) {
		// Use the same batched fetch path as the scheduled monitor so manual
		// and automatic checks cannot drift.
		results := fetchTwitchChannelsBatch(ctx, []string{channel.Login})
		result := results.Lookup(channel.Login)
		posted, err := a.checkChannelFetched(ctx, channel, webhooks, result.User, result.Err)
		return CheckSummary{Channels: 1, Posted: posted}, err
	})
	return nil
}

func (a *App) RunCheckNow(ctx context.Context) (CheckSummary, error) {
	if err := a.beginCheck(); err != nil {
		return CheckSummary{}, err
	}
	defer a.finishCheck()
	ctx, cancel := context.WithTimeout(ctx, defaultCheckTimeout)
	defer cancel()
	summary, err := a.runCheck(ctx)
	a.recordCheckResult(summary, err)
	return summary, err
}

func (a *App) runCheck(ctx context.Context) (CheckSummary, error) {
	cfg := a.ConfigSnapshot()
	summary := CheckSummary{}
	webhooks := cfg.Webhooks

	// Collect enabled channels first so one batched Twitch request can cover
	// every streamer. Posting stays sequential below to respect Discord rate
	// limits and to preserve dedupe/routing behavior.
	enabled := make([]Channel, 0, len(cfg.Channels))
	logins := make([]string, 0, len(cfg.Channels))
	for _, channel := range cfg.Channels {
		if !channel.Enabled {
			continue
		}
		enabled = append(enabled, channel)
		logins = append(logins, channel.Login)
	}

	var results twitchBatchResultSet
	if len(logins) > 0 && ctx.Err() == nil {
		results = fetchTwitchChannelsBatch(ctx, logins)
	}

	for _, channel := range enabled {
		summary.Channels++
		select {
		case <-ctx.Done():
			return summary, ctx.Err()
		default:
		}

		result := results.Lookup(channel.Login)
		posted, err := a.checkChannelFetched(ctx, channel, webhooks, result.User, result.Err)
		summary.Posted += posted
		if err != nil {
			summary.Errors++
		}
		if a.statusFor(channel.ID).Live {
			summary.Live++
		}
	}

	return summary, nil
}

func (a *App) finishCheck() {
	a.mu.Lock()
	a.checking = false
	a.lastCheck = time.Now()
	a.mu.Unlock()
}

func (a *App) statusFor(channelID string) ChannelStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.statuses[channelID]
}

func statusFromUser(user *twitchUser, now time.Time) ChannelStatus {
	status := ChannelStatus{
		LastChecked: now.UTC().Format(time.RFC3339),
	}
	if user.Stream != nil {
		status.Live = true
		status.Title = streamTitle(user.Stream)
		status.Game = strings.TrimSpace(user.Stream.Game.Name)
		status.Viewers = user.Stream.ViewersCount
		status.Thumbnail = firstNonEmpty(user.Stream.PreviewImageURL, user.BannerImageURL, user.ProfileImageURL)
		status.StartedAt = user.Stream.CreatedAt
	}
	if user.LastBroadcast != nil {
		status.LastTitle = strings.TrimSpace(user.LastBroadcast.Title)
		status.LastGame = strings.TrimSpace(user.LastBroadcast.Game.Name)
		status.LastStartedAt = user.LastBroadcast.StartedAt
		status.LastThumbnail = firstNonEmpty(user.BannerImageURL, user.LastBroadcast.Game.BoxArtURL, user.ProfileImageURL)
	}
	return status
}

func (a *App) ConfigSnapshot() Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return cloneConfig(a.cfg)
}

// StateSnapshot returns the read-only snapshot used by the dashboard API.
func (a *App) StateSnapshot() DashboardState {
	a.mu.RLock()
	cfg := cloneConfig(a.cfg)
	statuses := make(map[string]ChannelStatus, len(a.statuses))
	for id, status := range a.statuses {
		statuses[id] = status
	}
	activity := append([]Activity(nil), a.activity...)
	checking := a.checking
	lastCheck := a.lastCheck
	lastCheckSummary := a.lastCheckSummary
	lastCheckError := a.lastCheckError
	dataDir := filepath.Dir(a.configPath)
	update := a.updateStatus
	a.mu.RUnlock()
	if update.CurrentVersion == "" {
		update.CurrentVersion = Version
	}

	lastCheckText := ""
	if !lastCheck.IsZero() {
		lastCheckText = lastCheck.UTC().Format(time.RFC3339)
	}
	dashboardTokenSet := cfg.Settings.DashboardTokenHash != ""
	cfg.Settings.DashboardTokenHash = ""
	summary := DeliverySummary{WindowHours: 24}
	if a.history != nil {
		summary = a.history.Summary(time.Now(), 24*time.Hour)
	}
	return DashboardState{
		Version:               Version,
		Config:                cfg,
		Statuses:              statuses,
		Activity:              activity,
		Checking:              checking,
		LastCheck:             lastCheckText,
		LastCheckSummary:      lastCheckSummary,
		LastCheckError:        lastCheckError,
		DataDir:               dataDir,
		Platform:              platformName(),
		StartAtLoginSupported: startAtLoginSupported(),
		Placeholders:          templatePlaceholders,
		DefaultTemplate:       defaultTemplate(),
		DefaultEndedTemplate:  defaultEndedTemplate(),
		DashboardTokenSet:     dashboardTokenSet,
		Update:                update,
		TwitchConnectEnabled:  twitchOAuthClientID() != "",
		DeliverySummary:       summary,
	}
}

func (a *App) UpdateSettings(settings Settings) error {
	settings.PollSeconds = normalizePollSeconds(settings.PollSeconds)
	settings.Theme = normalizeTheme(settings.Theme)

	a.mu.RLock()
	old := a.cfg.Settings
	a.mu.RUnlock()
	if settings.StartAtLogin != old.StartAtLogin {
		if err := setAutoStart(settings.StartAtLogin); err != nil {
			return err
		}
	}

	a.mu.Lock()
	settings.DashboardTokenHash = a.cfg.Settings.DashboardTokenHash
	a.cfg.Settings = settings
	err := a.persistLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.wakeMonitor()
	return nil
}

func (a *App) TogglePause() (bool, error) {
	a.mu.Lock()
	paused := !a.cfg.Settings.Paused
	a.cfg.Settings.Paused = paused
	err := a.persistLocked()
	a.mu.Unlock()
	if err != nil {
		return paused, err
	}
	a.wakeMonitor()
	if paused {
		a.addActivity(deliveryLevelInfo, "Monitoring paused.")
	} else {
		a.addActivity(deliveryLevelInfo, "Monitoring resumed.")
		if a.enableAutoCheck {
			_ = a.StartCheck()
		}
	}
	return paused, nil
}

func (a *App) IsPaused() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Settings.Paused
}

func (a *App) pollInterval() time.Duration {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return time.Duration(normalizePollSeconds(a.cfg.Settings.PollSeconds)) * time.Second
}

func (a *App) wakeMonitor() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

const maxActivityEntries = 100

func (a *App) addActivity(level LogLevel, message string) {
	a.mu.Lock()
	a.addActivityLocked(level, message)
	a.mu.Unlock()
}

// addActivityLocked appends an activity entry and enforces the bounded feed.
// The caller must hold a.mu.
func (a *App) addActivityLocked(level LogLevel, message string) {
	a.activity = append(a.activity, Activity{ID: newID(), Time: time.Now(), Level: level, Message: message})
	if len(a.activity) > maxActivityEntries {
		a.activity = a.activity[len(a.activity)-maxActivityEntries:]
	}
}

func (a *App) persistLocked() error {
	if err := saveConfig(a.configPath, a.cfg); err != nil {
		a.addActivityLocked("error", err.Error())
		return err
	}
	return nil
}

func (a *App) channelIndexLocked(id string) int {
	return channelIndexIn(&a.cfg, id)
}

func (a *App) channelByLoginLocked(login string) *Channel {
	return channelByLoginIn(&a.cfg, login)
}

func channelIndexIn(cfg *Config, id string) int {
	for i, channel := range cfg.Channels {
		if channel.ID == id {
			return i
		}
	}
	return -1
}

func channelByLoginIn(cfg *Config, login string) *Channel {
	for i := range cfg.Channels {
		if strings.EqualFold(cfg.Channels[i].Login, login) {
			return &cfg.Channels[i]
		}
	}
	return nil
}

// mutateState applies fn to cloned config and status snapshots under the write
// lock. When fn reports a change, the config is normalized and persisted; a
// failure restores both snapshots so callers never see a partial write.
func (a *App) mutateState(fn func(cfg *Config, statuses map[string]ChannelStatus) (bool, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	previousCfg := a.cfg
	previousStatuses := a.statuses
	nextCfg := cloneConfig(a.cfg)
	nextStatuses := make(map[string]ChannelStatus, len(a.statuses))
	for id, status := range a.statuses {
		nextStatuses[id] = status
	}
	changed, err := fn(&nextCfg, nextStatuses)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	normalizeConfig(&nextCfg)
	a.cfg = nextCfg
	a.statuses = nextStatuses
	if err := a.persistLocked(); err != nil {
		a.cfg = previousCfg
		a.statuses = previousStatuses
		return err
	}
	return nil
}

func (a *App) mutateConfig(fn func(cfg *Config) error) error {
	return a.mutateState(func(cfg *Config, _ map[string]ChannelStatus) (bool, error) {
		return true, fn(cfg)
	})
}

func (a *App) webhookIndexLocked(id string) int {
	for i, webhook := range a.cfg.Webhooks {
		if webhook.ID == id {
			return i
		}
	}
	return -1
}

func findWebhook(webhooks []Webhook, id string) *Webhook {
	for i := range webhooks {
		if webhooks[i].ID == id {
			return &webhooks[i]
		}
	}
	return nil
}

func (a *App) DataDir() string {
	return filepath.Dir(a.configPath)
}

func (a *App) OpenDataFolder() error {
	return openFolder(a.DataDir())
}
