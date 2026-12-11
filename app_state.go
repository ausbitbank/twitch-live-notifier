package main

import (
	"path/filepath"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
)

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
		status.Thumbnail = formatutil.FirstNonEmpty(user.Stream.PreviewImageURL, user.BannerImageURL, user.ProfileImageURL)
		status.StartedAt = user.Stream.CreatedAt
	}
	if user.LastBroadcast != nil {
		status.LastTitle = strings.TrimSpace(user.LastBroadcast.Title)
		status.LastGame = strings.TrimSpace(user.LastBroadcast.Game.Name)
		status.LastStartedAt = user.LastBroadcast.StartedAt
		status.LastThumbnail = formatutil.FirstNonEmpty(user.BannerImageURL, user.LastBroadcast.Game.BoxArtURL, user.ProfileImageURL)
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

func (a *App) DataDir() string {
	return filepath.Dir(a.configPath)
}

func (a *App) OpenDataFolder() error {
	return openFolder(a.DataDir())
}
