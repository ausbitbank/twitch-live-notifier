package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type configExport struct {
	Version    int       `json:"version"`
	ExportedAt string    `json:"exported_at"`
	Redacted   bool      `json:"redacted"`
	Channels   []Channel `json:"channels"`
	Webhooks   []Webhook `json:"webhooks"`
	Settings   Settings  `json:"settings"`
}

// ExportConfig returns a backup. Secrets are redacted by default; callers must
// explicitly ask to include live webhook URLs.
func (a *App) ExportConfig(includeSecrets bool) configExport {
	return exportConfigFrom(a.ConfigSnapshot(), includeSecrets, time.Now())
}

func exportConfigFrom(cfg Config, includeSecrets bool, now time.Time) configExport {
	exported := configExport{
		Version:    configVersion,
		ExportedAt: now.UTC().Format(time.RFC3339),
		Redacted:   !includeSecrets,
		Channels:   cfg.Channels,
		Webhooks:   cfg.Webhooks,
		Settings:   cfg.Settings,
	}
	exported.Settings.DashboardTokenHash = ""
	for i := range exported.Webhooks {
		webhook := &exported.Webhooks[i]
		webhook.URLSecretID = ""
		if includeSecrets {
			webhook.URLRedacted = false
		} else {
			webhook.URL = ""
			webhook.URLRedacted = true
		}
	}
	for channelIndex := range exported.Channels {
		for destinationIndex := range exported.Channels[channelIndex].Destinations {
			record := exported.Channels[channelIndex].Destinations[destinationIndex].LiveMessage
			if record == nil {
				continue
			}
			record.WebhookURLSecretID = ""
			if !includeSecrets {
				record.WebhookURL = ""
			}
		}
	}
	return exported
}

func (a *App) ExportConfigJSON(includeSecrets bool) ([]byte, error) {
	data, err := json.MarshalIndent(a.ExportConfig(includeSecrets), "", "  ")
	if err != nil {
		return nil, errors.New("could not encode the backup")
	}
	return append(data, '\n'), nil
}

// ImportConfig replaces the active config with a validated backup. Redacted
// webhook URLs are accepted but marked invalid until the user re-enters them.
func (a *App) ImportConfig(data []byte) error {
	return a.importConfigLabeled(data, "Restored settings from a backup.", "import-restored")
}

func (a *App) importConfigLabeled(data []byte, label, reason string) error {
	if len(data) == 0 {
		return errors.New("the backup file is empty")
	}
	var exported configExport
	if err := json.Unmarshal(data, &exported); err != nil {
		return errors.New("the backup file is not valid JSON")
	}
	if exported.Version > configVersion {
		return fmt.Errorf("this backup was made by a newer version (schema %d)", exported.Version)
	}
	cfg := Config{
		Version:  exported.Version,
		Channels: exported.Channels,
		Webhooks: exported.Webhooks,
		Settings: exported.Settings,
	}
	if cfg.Version == 0 {
		cfg.Version = configVersion
	}
	cfg.Settings.DashboardTokenHash = ""
	normalizeConfig(&cfg)
	for i := range cfg.Webhooks {
		webhook := &cfg.Webhooks[i]
		webhook.URLSecretID = ""
		if strings.TrimSpace(webhook.URL) == "" {
			webhook.Invalid = true
			webhook.LastError = redactedURLMessage
			webhook.LastErrorAt = time.Now().UTC().Format(time.RFC3339)
			continue
		}
		normalized, urlErr := normalizeWebhookURL(webhook.URL)
		if urlErr != nil {
			webhook.Invalid = true
			webhook.LastError = "The backup contains an invalid webhook URL. Re-enter it on the Destinations page."
			webhook.LastErrorAt = time.Now().UTC().Format(time.RFC3339)
			continue
		}
		webhook.URL = normalized
		webhook.Invalid = false
		webhook.LastError = ""
		webhook.LastErrorAt = ""
	}
	if len(cfg.Webhooks) == 0 && len(cfg.Channels) == 0 {
		return errors.New("the backup has no streamers or destinations")
	}

	err := a.mutateStateLabeled(label, reason, func(current *Config, statuses map[string]ChannelStatus) (bool, error) {
		kept := make(map[string]ChannelStatus, len(cfg.Channels))
		for _, channel := range cfg.Channels {
			if status, ok := statuses[channel.ID]; ok {
				kept[channel.ID] = status
			}
		}
		for id := range statuses {
			delete(statuses, id)
		}
		for id, status := range kept {
			statuses[id] = status
		}
		*current = cfg
		return true, nil
	})
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelSuccess, "Restored settings from a backup.")
	a.wakeMonitor()
	return nil
}

func configExportFilename(includeSecrets bool) string {
	suffix := "redacted"
	if includeSecrets {
		suffix = "with-secrets"
	}
	return "twitch-live-config-" + time.Now().Format("20060102-150405") + "-" + suffix + ".json"
}
