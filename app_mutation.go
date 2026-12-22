package main

import (
	"fmt"
	"strings"
	"time"
)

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
	return a.persistLockedLabeled("", "", false)
}

func (a *App) persistLockedLabeled(forcedLabel, forcedReason string, forceSnapshot bool) error {
	previousCfg, previousStatuses := a.persistBaselineLocked()
	if err := saveConfig(a.configPath, a.cfg); err != nil {
		a.addActivityLocked(deliveryLevelError, err.Error())
		return fmt.Errorf("%w: %w", errStateSave, err)
	}
	a.recordSaveLocked(previousCfg, previousStatuses, forcedLabel, forcedReason, forceSnapshot)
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
	return a.mutateStateLabeled("", "", fn)
}

func (a *App) mutateStateLabeled(forcedLabel, forcedReason string, fn func(cfg *Config, statuses map[string]ChannelStatus) (bool, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seedEditBaselineLocked()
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
	if err := a.persistLockedLabeled(forcedLabel, forcedReason, true); err != nil {
		a.cfg = previousCfg
		a.statuses = previousStatuses
		return err
	}
	return nil
}

// mutateConfig is the unconditional form of mutateState: it always commits
// and persists when fn succeeds. Use mutateState when a no-op must be skipped.
func (a *App) mutateConfig(fn func(cfg *Config) error) error {
	return a.mutateState(func(cfg *Config, _ map[string]ChannelStatus) (bool, error) {
		return true, fn(cfg)
	})
}

func webhookIndexIn(cfg *Config, id string) int {
	for i, webhook := range cfg.Webhooks {
		if webhook.ID == id {
			return i
		}
	}
	return -1
}

func (a *App) webhookIndexLocked(id string) int {
	return webhookIndexIn(&a.cfg, id)
}

func findWebhook(webhooks []Webhook, id string) *Webhook {
	for i := range webhooks {
		if webhooks[i].ID == id {
			return &webhooks[i]
		}
	}
	return nil
}
