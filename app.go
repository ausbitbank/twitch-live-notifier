package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	Channels int `json:"channels"`
	Live     int `json:"live"`
	Posted   int `json:"posted"`
	Errors   int `json:"errors"`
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
// Startup paths call it explicitly so constructing an App does not write
// config.json for read-only commands such as --doctor. Loading secrets can
// still initialize the fallback key file on first use.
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
	errAppNotStarted       = errors.New("the app has not started yet")
	errStateSave           = errors.New("could not save settings")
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
	if a.ctx == nil {
		return errAppNotStarted
	}
	return a.beginCheckLocked()
}

// beginChannelCheck performs the start preconditions and returns the channel
// snapshot in one lock.
func (a *App) beginChannelCheck(id string) (Channel, []Webhook, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx == nil {
		return Channel{}, nil, errAppNotStarted
	}
	if err := a.beginCheckLocked(); err != nil {
		return Channel{}, nil, err
	}
	index := a.channelIndexLocked(id)
	if index < 0 {
		a.checking = false
		return Channel{}, nil, errChannelNotFound
	}
	return a.cfg.Channels[index], append([]Webhook(nil), a.cfg.Webhooks...), nil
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
		defer a.finishCheck()
		ctx, cancel := context.WithTimeout(parent, defaultCheckTimeout)
		defer cancel()
		summary, err := run(ctx)
		a.recordCheckResult(summary, err)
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

// triggerCheckBestEffort starts a check when auto-checks are enabled, ignoring
// the normal "already running" and "not started" outcomes.
func (a *App) triggerCheckBestEffort() {
	if !a.enableAutoCheck {
		return
	}
	if err := a.StartCheck(); err != nil && !errors.Is(err, errCheckInProgress) && !errors.Is(err, errAppNotStarted) {
		a.addActivity(deliveryLevelError, "Could not start a check: "+err.Error())
	}
}

// StartCheck starts an asynchronous check. It returns an error when the app
// has not been started or another check is already running.
func (a *App) StartCheck() error {
	if err := a.beginCheck(); err != nil {
		return err
	}
	a.spawnCheck(func(ctx context.Context) (CheckSummary, error) {
		return a.runCheck(ctx)
	})
	return nil
}

func (a *App) StartChannelCheck(id string) error {
	channel, webhooks, err := a.beginChannelCheck(id)
	if err != nil {
		return err
	}

	a.spawnCheck(func(ctx context.Context) (CheckSummary, error) {
		// Use the same batched fetch path as the scheduled monitor so manual
		// and automatic checks cannot drift.
		results := fetchTwitchChannelsBatch(ctx, []string{channel.Login})
		result := results.Lookup(channel.Login)
		posted, err := a.checkChannelFetched(ctx, channel, webhooks, result.User, result.Err)
		summary := CheckSummary{Channels: 1, Posted: posted}
		if a.statusFor(channel.ID).Live {
			summary.Live = 1
		}
		if err != nil {
			summary.Errors = 1
		}
		return summary, err
	})
	return nil
}

func (a *App) RunCheckNow(ctx context.Context) (CheckSummary, error) {
	a.mu.Lock()
	if err := a.beginCheckLocked(); err != nil {
		a.mu.Unlock()
		return CheckSummary{}, err
	}
	a.mu.Unlock()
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
