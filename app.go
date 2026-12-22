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

	lastWake                 time.Time
	consecutiveCheckFailures int
	recentlyLive             map[string]time.Time
	opsState                 opsAlertState
	scheduleFetcher          func(ctx context.Context, login string, now time.Time) (*twitchScheduleSegment, error)
	opsPost                  func(ctx context.Context, webhookURL, content string) error
	opsHeartbeat             func(ctx context.Context, heartbeatURL string) error

	twitchMu      sync.Mutex
	twitchImports map[string]*twitchImportSession

	catchUpFetcher  func(ctx context.Context, login string) (*twitchUser, error)
	catchUpMu       sync.Mutex
	catchUpStarted  bool
	catchUpModeSeen string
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
		recentlyLive:    make(map[string]time.Time),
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

	now := time.Now()
	lastTick := now
	if a.monitorStartupCatchUp(now) && !a.IsPaused() {
		_ = a.StartCheck()
	}
	firstIteration := true

	for {
		a.maybeRunCatchUpScan(ctx)
		now = time.Now()
		normal := a.configuredPollInterval()
		delay := normal
		if firstIteration {
			delay = time.Second
			firstIteration = false
		} else if !a.IsPaused() {
			if a.isChecking() {
				if delay > time.Second {
					delay = time.Second
				}
			} else if dueDelay, ok := a.nextDueDelay(now, normal); ok && dueDelay < delay {
				delay = dueDelay
			}
		}
		timer := time.NewTimer(delay)

		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-a.wake:
			timer.Stop()
			now = time.Now()
			lastTick = now
			a.evaluateOpsAlerts(ctx, now)
			if !a.IsPaused() && !a.isChecking() {
				_ = a.StartCheck()
			}
		case <-timer.C:
			now = time.Now()
			elapsed := wallElapsed(lastTick, now)
			lastTick = now
			if a.checkWakeCatchUp(now, elapsed, delay) {
				a.evaluateOpsAlerts(ctx, now)
				if !a.IsPaused() {
					_ = a.StartCheck()
				}
				continue
			}
			a.evaluateOpsAlerts(ctx, now)
			if a.IsPaused() {
				continue
			}
			if a.isChecking() {
				continue
			}
			due := a.dueLogins(now, normal)
			if len(due) == 0 {
				continue
			}
			_ = a.startScheduledCheck(due)
		}
	}
}

func (a *App) recordWake(now time.Time) {
	a.mu.Lock()
	a.lastWake = now
	a.mu.Unlock()
}

func (a *App) monitorStartupCatchUp(now time.Time) bool {
	a.mu.RLock()
	lastCheck := a.lastCheck
	a.mu.RUnlock()
	if lastCheck.IsZero() {
		return false
	}
	if !wakeCatchUpNeeded(wallElapsed(lastCheck, now), a.activePollInterval(now)) {
		return false
	}
	a.recordWake(now)
	return true
}

func (a *App) checkWakeCatchUp(now time.Time, elapsed, expected time.Duration) bool {
	if !wakeCatchUpNeeded(elapsed, expected) {
		return false
	}
	a.recordWake(now)
	return true
}

func (a *App) isChecking() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.checking
}

func (a *App) noteChannelLive(channelID string) {
	a.mu.Lock()
	if a.recentlyLive != nil {
		delete(a.recentlyLive, channelID)
	}
	a.mu.Unlock()
}

func (a *App) noteChannelEnded(channelID string, now time.Time) {
	a.mu.Lock()
	if a.recentlyLive == nil {
		a.recentlyLive = make(map[string]time.Time)
	}
	a.recentlyLive[channelID] = now
	a.mu.Unlock()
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
		ctx, cancel := context.WithTimeout(parent, defaultCheckTimeout)
		defer cancel()
		summary, err := run(ctx)
		a.recordCheckResult(summary, err)
		a.finishCheck()
		a.afterCheckOps(ctx, summary, err, time.Now())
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
	if err != nil || summary.Errors > 0 {
		a.consecutiveCheckFailures++
	} else {
		a.consecutiveCheckFailures = 0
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
		previous := a.statusFor(channel.ID)
		results := fetchTwitchChannelsBatch(ctx, []string{channel.Login})
		result := results.Lookup(channel.Login)
		posted, err := a.checkChannelFetched(ctx, channel, webhooks, result.User, result.Err)
		summary := CheckSummary{Channels: 1, Posted: posted}
		current := a.statusFor(channel.ID)
		if current.Live {
			summary.Live = 1
			a.noteChannelLive(channel.ID)
		} else if previous.Live {
			a.noteChannelEnded(channel.ID, time.Now())
		}
		if err != nil {
			summary.Errors = 1
		}
		if err == nil && !current.Live {
			a.processScheduleReminders(ctx, channel, webhooks, time.Now())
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
	a.finishCheck()
	a.afterCheckOps(ctx, summary, err, time.Now())
	return summary, err
}

func (a *App) runCheck(ctx context.Context) (CheckSummary, error) {
	cfg := a.ConfigSnapshot()
	enabled := make([]Channel, 0, len(cfg.Channels))
	for _, channel := range cfg.Channels {
		if channel.Enabled {
			enabled = append(enabled, channel)
		}
	}
	return a.runCheckChannels(ctx, enabled, cfg.Webhooks)
}

func (a *App) runScheduledCheck(ctx context.Context, logins []string) (CheckSummary, error) {
	cfg := a.ConfigSnapshot()
	wanted := make(map[string]bool, len(logins))
	for _, login := range logins {
		wanted[login] = true
	}
	enabled := make([]Channel, 0, len(logins))
	for _, channel := range cfg.Channels {
		if channel.Enabled && wanted[channel.Login] {
			enabled = append(enabled, channel)
		}
	}
	return a.runCheckChannels(ctx, enabled, cfg.Webhooks)
}

func (a *App) startScheduledCheck(logins []string) error {
	if len(logins) == 0 {
		return nil
	}
	if err := a.beginCheck(); err != nil {
		return err
	}
	a.spawnCheck(func(ctx context.Context) (CheckSummary, error) {
		return a.runScheduledCheck(ctx, logins)
	})
	return nil
}

func (a *App) runCheckChannels(ctx context.Context, enabled []Channel, webhooks []Webhook) (CheckSummary, error) {
	summary := CheckSummary{}

	// Collect enabled channels first so one batched Twitch request can cover
	// every streamer. Posting stays sequential below to respect Discord rate
	// limits and to preserve dedupe/routing behavior.
	logins := make([]string, 0, len(enabled))
	for _, channel := range enabled {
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

		previous := a.statusFor(channel.ID)
		result := results.Lookup(channel.Login)
		posted, err := a.checkChannelFetched(ctx, channel, webhooks, result.User, result.Err)
		summary.Posted += posted
		current := a.statusFor(channel.ID)
		if current.Live {
			summary.Live++
			a.noteChannelLive(channel.ID)
		} else if previous.Live {
			a.noteChannelEnded(channel.ID, time.Now())
		}
		if err != nil {
			summary.Errors++
		}
		if err == nil && !current.Live {
			a.processScheduleReminders(ctx, channel, webhooks, time.Now())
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
