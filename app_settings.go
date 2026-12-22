package main

import (
	"time"
)

func (a *App) UpdateSettings(settings Settings) error {
	settings.PollSeconds = normalizePollSeconds(settings.PollSeconds)
	settings.Theme = normalizeTheme(settings.Theme)
	settings.Language = normalizeLanguage(settings.Language)
	settings.CatchUpMissed = normalizeCatchUpMissed(settings.CatchUpMissed)
	settings.OpsAlerts = normalizeOpsAlerts(settings.OpsAlerts)
	settings.TrustedProxies = normalizeTrustedProxies(settings.TrustedProxies)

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
	if settings.Paused {
		a.clearOpsIncidents()
	}
	a.wakeMonitor()
	return nil
}

func (a *App) TogglePause() (bool, error) {
	paused := false
	err := a.mutateConfig(func(cfg *Config) error {
		paused = !cfg.Settings.Paused
		cfg.Settings.Paused = paused
		return nil
	})
	if err != nil {
		return paused, err
	}
	a.wakeMonitor()
	if paused {
		a.clearOpsIncidents()
		a.addActivity(deliveryLevelInfo, "Monitoring paused.")
	} else {
		a.addActivity(deliveryLevelInfo, "Monitoring resumed.")
		a.triggerCheckBestEffort()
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
