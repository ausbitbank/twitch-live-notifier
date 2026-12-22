package main

import (
	"strings"
	"time"
	"twitch-live-notifier/internal/secret"
)

const redactedURLMessage = "The webhook URL was redacted in this backup. Re-enter it on the Destinations page."

// resolveConfigSecrets fills in webhook URLs that live in the secret store.
// A missing or unreadable secret does not make the whole config unreadable; the
// destination is marked invalid so the user can re-enter the URL.
func resolveConfigSecrets(cfg *Config, dir string) {
	store, err := secret.Open(dir)
	if err != nil {
		markSecretUnavailable(cfg)
		return
	}
	for i := range cfg.Webhooks {
		webhook := &cfg.Webhooks[i]
		if strings.TrimSpace(webhook.URL) != "" || strings.TrimSpace(webhook.URLSecretID) == "" {
			continue
		}
		value, err := store.Get(webhook.URLSecretID)
		if err != nil {
			webhook.Invalid = true
			webhook.LastError = redactedURLMessage
			webhook.LastErrorAt = time.Now().UTC().Format(time.RFC3339)
			continue
		}
		webhook.URL = value
	}
	for channelIndex := range cfg.Channels {
		for destinationIndex := range cfg.Channels[channelIndex].Destinations {
			destination := &cfg.Channels[channelIndex].Destinations[destinationIndex]
			record := destination.LiveMessage
			if record != nil && strings.TrimSpace(record.WebhookURL) == "" && strings.TrimSpace(record.WebhookURLSecretID) != "" {
				if value, err := store.Get(record.WebhookURLSecretID); err == nil {
					record.WebhookURL = value
				}
			}
			ended := destination.Ended
			if ended != nil && strings.TrimSpace(ended.WebhookURL) == "" && strings.TrimSpace(ended.WebhookURLSecretID) != "" {
				if value, err := store.Get(ended.WebhookURLSecretID); err == nil {
					ended.WebhookURL = value
				}
			}
		}
	}
	if cfg.Settings.OpsAlerts != nil && strings.TrimSpace(cfg.Settings.OpsAlerts.WebhookURL) == "" && strings.TrimSpace(cfg.Settings.OpsAlerts.WebhookURLSecretID) != "" {
		if value, err := store.Get(cfg.Settings.OpsAlerts.WebhookURLSecretID); err == nil {
			cfg.Settings.OpsAlerts.WebhookURL = value
		}
	}
}

func markSecretUnavailable(cfg *Config) {
	now := time.Now().UTC().Format(time.RFC3339)
	for i := range cfg.Webhooks {
		webhook := &cfg.Webhooks[i]
		if strings.TrimSpace(webhook.URLSecretID) == "" || strings.TrimSpace(webhook.URL) != "" {
			continue
		}
		webhook.Invalid = true
		webhook.LastError = redactedURLMessage
		webhook.LastErrorAt = now
	}
}

// protectConfigSecrets returns a copy of the config where webhook URLs have
// been moved into the secret store. If anything fails, the original config is
// returned unchanged so a keyring problem cannot silently blank the URLs.
func protectConfigSecrets(cfg Config, dir string) Config {
	store, err := secret.Open(dir)
	if err != nil {
		return cfg
	}
	protected := cloneConfig(cfg)
	for i := range protected.Webhooks {
		webhook := &protected.Webhooks[i]
		if strings.TrimSpace(webhook.URL) == "" {
			continue
		}
		if strings.TrimSpace(webhook.URLSecretID) == "" {
			webhook.URLSecretID = "url-" + webhook.ID
		}
		if err := store.Set(webhook.URLSecretID, webhook.URL); err != nil {
			return cfg
		}
		webhook.URL = ""
		webhook.URLRedacted = false
	}
	for channelIndex := range protected.Channels {
		for destinationIndex := range protected.Channels[channelIndex].Destinations {
			destination := &protected.Channels[channelIndex].Destinations[destinationIndex]
			record := destination.LiveMessage
			if record != nil && strings.TrimSpace(record.WebhookURL) != "" {
				if strings.TrimSpace(record.WebhookURLSecretID) == "" {
					record.WebhookURLSecretID = "msg-" + protected.Channels[channelIndex].ID + "-" + destination.WebhookID
				}
				if err := store.Set(record.WebhookURLSecretID, record.WebhookURL); err != nil {
					return cfg
				}
				record.WebhookURL = ""
			}
			ended := destination.Ended
			if ended != nil && strings.TrimSpace(ended.WebhookURL) != "" {
				if strings.TrimSpace(ended.WebhookURLSecretID) == "" {
					ended.WebhookURLSecretID = "ended-" + protected.Channels[channelIndex].ID + "-" + destination.WebhookID
				}
				if err := store.Set(ended.WebhookURLSecretID, ended.WebhookURL); err != nil {
					return cfg
				}
				ended.WebhookURL = ""
			}
		}
	}
	if ops := protected.Settings.OpsAlerts; ops != nil && strings.TrimSpace(ops.WebhookURL) != "" {
		if strings.TrimSpace(ops.WebhookURLSecretID) == "" {
			ops.WebhookURLSecretID = "ops-alerts"
		}
		if err := store.Set(ops.WebhookURLSecretID, ops.WebhookURL); err != nil {
			return cfg
		}
		ops.WebhookURL = ""
	}
	allowed := map[string]bool{}
	for _, webhook := range protected.Webhooks {
		if webhook.URLSecretID != "" {
			allowed[webhook.URLSecretID] = true
		}
	}
	for _, channel := range protected.Channels {
		for _, destination := range channel.Destinations {
			if destination.LiveMessage != nil && destination.LiveMessage.WebhookURLSecretID != "" {
				allowed[destination.LiveMessage.WebhookURLSecretID] = true
			}
			if destination.Ended != nil && destination.Ended.WebhookURLSecretID != "" {
				allowed[destination.Ended.WebhookURLSecretID] = true
			}
		}
	}
	if protected.Settings.OpsAlerts != nil && protected.Settings.OpsAlerts.WebhookURLSecretID != "" {
		allowed[protected.Settings.OpsAlerts.WebhookURLSecretID] = true
	}
	for _, id := range store.IDs() {
		if !allowed[id] {
			store.Delete(id)
		}
	}
	if err := store.Save(); err != nil {
		return cfg
	}
	return protected
}
