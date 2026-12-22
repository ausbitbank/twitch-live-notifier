package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *App) SetChannelFilters(id string, filters StreamFilters) error {
	validated, err := validateStreamFilters(filters)
	if err != nil {
		return err
	}

	name := ""
	err = a.mutateConfig(func(cfg *Config) error {
		index := channelIndexIn(cfg, id)
		if index < 0 {
			return errChannelNotFound
		}
		cfg.Channels[index].Filters = validated
		name = cfg.Channels[index].DisplayName
		return nil
	})
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Updated filters for "+name+".")
	a.triggerCheckBestEffort()
	return nil
}

// SetChannelGroups replaces a channel's group tags after normalizing them.
func (a *App) SetChannelGroups(id string, groups []string) error {
	normalized := normalizeGroups(groups)
	name := ""
	err := a.mutateConfig(func(cfg *Config) error {
		index := channelIndexIn(cfg, id)
		if index < 0 {
			return errChannelNotFound
		}
		cfg.Channels[index].Groups = normalized
		name = cfg.Channels[index].DisplayName
		return nil
	})
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Updated groups for "+name+".")
	return nil
}

// AddChannelContext validates a login, fetches its public profile, and appends
// it. The request context lets a slow or cancelled dashboard request stop
// waiting without leaving a partial channel behind.
func (a *App) AddChannelContext(ctx context.Context, loginInput string) (Channel, error) {
	login, err := normalizeTwitchLogin(loginInput)
	if err != nil {
		return Channel{}, err
	}

	a.mu.RLock()
	if a.channelByLoginLocked(login) != nil {
		a.mu.RUnlock()
		return Channel{}, fmt.Errorf("%s is already in your streamer list", login)
	}
	webhooks := append([]Webhook(nil), a.cfg.Webhooks...)
	a.mu.RUnlock()

	user, err := fetchTwitchChannel(ctx, login)
	if err != nil {
		return Channel{}, err
	}

	channel := Channel{
		ID:          newID(),
		Login:       login,
		DisplayName: displayNameFor(user, login),
		AvatarURL:   user.ProfileImageURL,
		BannerURL:   user.BannerImageURL,
		Enabled:     true,
	}
	if len(webhooks) == 1 {
		channel.Destinations = []Destination{{WebhookID: webhooks[0].ID}}
	}

	a.mu.Lock()
	if a.channelByLoginLocked(login) != nil {
		a.mu.Unlock()
		return Channel{}, fmt.Errorf("%s is already in your streamer list", login)
	}
	a.cfg.Channels = append(a.cfg.Channels, channel)
	previousStatus, hadStatus := a.statuses[channel.ID]
	a.statuses[channel.ID] = statusFromUser(user, time.Now())
	if err := a.persistLocked(); err != nil {
		// Roll back so callers never see a channel that was not durably saved.
		a.cfg.Channels = a.cfg.Channels[:len(a.cfg.Channels)-1]
		if hadStatus {
			a.statuses[channel.ID] = previousStatus
		} else {
			delete(a.statuses, channel.ID)
		}
		a.mu.Unlock()
		return Channel{}, err
	}
	a.mu.Unlock()

	a.addActivity(deliveryLevelSuccess, "Added "+channel.DisplayName+".")
	a.triggerCheckBestEffort()
	return channel, nil
}

func (a *App) RemoveChannel(id string) error {
	name := ""
	err := a.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
		index := channelIndexIn(cfg, id)
		if index < 0 {
			return false, errChannelNotFound
		}
		name = cfg.Channels[index].DisplayName
		cfg.Channels = append(cfg.Channels[:index], cfg.Channels[index+1:]...)
		delete(statuses, id)
		return true, nil
	})
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Removed "+name+".")
	return nil
}

func (a *App) SetChannelEnabled(id string, enabled bool) error {
	name := ""
	err := a.mutateConfig(func(cfg *Config) error {
		index := channelIndexIn(cfg, id)
		if index < 0 {
			return errChannelNotFound
		}
		cfg.Channels[index].Enabled = enabled
		name = cfg.Channels[index].DisplayName
		return nil
	})
	if err != nil {
		return err
	}
	message := "Paused " + name + "."
	if enabled {
		message = "Resumed " + name + "."
	}
	a.addActivity(deliveryLevelInfo, message)
	if enabled {
		a.triggerCheckBestEffort()
	}
	return nil
}

func (a *App) SetChannelDiscordID(id, rawDiscordID string) error {
	discordID, err := normalizeDiscordID(rawDiscordID)
	if err != nil {
		return err
	}

	name := ""
	err = a.mutateState(func(cfg *Config, _ map[string]ChannelStatus) (bool, error) {
		index := channelIndexIn(cfg, id)
		if index < 0 {
			return false, errChannelNotFound
		}
		if cfg.Channels[index].DiscordID == discordID {
			name = cfg.Channels[index].DisplayName
			return false, nil
		}
		cfg.Channels[index].DiscordID = discordID
		name = cfg.Channels[index].DisplayName
		return true, nil
	})
	if err != nil {
		return err
	}
	if discordID == "" {
		a.addActivity(deliveryLevelInfo, "Removed Discord ping for "+name+".")
	} else {
		a.addActivity(deliveryLevelInfo, "Updated Discord ping for "+name+".")
	}
	return nil
}

func (a *App) SetDestinations(channelID string, webhookIDs []string) error {
	name := ""
	added := false
	err := a.mutateConfig(func(cfg *Config) error {
		index := channelIndexIn(cfg, channelID)
		if index < 0 {
			return errChannelNotFound
		}
		existing := make(map[string]Destination)
		for _, destination := range cfg.Channels[index].Destinations {
			existing[destination.WebhookID] = destination
		}
		selected := make(map[string]bool, len(webhookIDs))
		destinations := make([]Destination, 0, len(webhookIDs))
		for _, webhookID := range webhookIDs {
			if selected[webhookID] || webhookIndexIn(cfg, webhookID) < 0 {
				continue
			}
			selected[webhookID] = true
			if destination, ok := existing[webhookID]; ok {
				destinations = append(destinations, destination)
			} else {
				destinations = append(destinations, Destination{WebhookID: webhookID})
				added = true
			}
		}
		name = cfg.Channels[index].DisplayName
		cfg.Channels[index].Destinations = destinations
		return nil
	})
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Updated destinations for "+name+".")
	if added {
		a.triggerCheckBestEffort()
	}
	return nil
}

func (a *App) SetRouteTemplate(channelID, webhookID string, template *Template) error {
	var validated *Template
	if template != nil {
		value, err := validateTemplate(*template)
		if err != nil {
			return err
		}
		validated = &value
	}

	channelName := ""
	webhookLabel := ""
	err := a.mutateConfig(func(cfg *Config) error {
		channelIndex := channelIndexIn(cfg, channelID)
		if channelIndex < 0 {
			return errChannelNotFound
		}
		webhookIndex := webhookIndexIn(cfg, webhookID)
		if webhookIndex < 0 {
			return errDestinationNotFound
		}
		found := false
		for i := range cfg.Channels[channelIndex].Destinations {
			destination := &cfg.Channels[channelIndex].Destinations[i]
			if destination.WebhookID != webhookID {
				continue
			}
			destination.Template = validated
			found = true
			break
		}
		if !found {
			return errors.New("this streamer is not connected to that destination")
		}
		channelName = cfg.Channels[channelIndex].DisplayName
		webhookLabel = cfg.Webhooks[webhookIndex].Label
		return nil
	})
	if err != nil {
		return err
	}
	if validated == nil {
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Using the %s template for %s.", webhookLabel, channelName))
	} else {
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Saved a custom template for %s → %s.", channelName, webhookLabel))
	}
	return nil
}

// RouteOverridesInput describes partial edits to a channel route's overrides.
// Nil optional fields and false clear flags leave the existing override alone;
// an empty string explicitly clears that string field.
type RouteOverridesInput struct {
	HasTemplate   bool
	Template      *Template
	ClearTemplate bool
	Reset         bool

	Filters      *StreamFilters
	ClearFilters bool

	ThreadID   *string
	ThreadName *string
	Username   *string
	AvatarURL  *string

	Buttons *[]TemplateButton

	Cleanup      *CleanupSettings
	ClearCleanup bool
}

func (a *App) SetRouteOverrides(channelID, webhookID string, input RouteOverridesInput) error {
	hasTemplateChange := input.HasTemplate || input.Template != nil || input.ClearTemplate
	hasMutation := hasTemplateChange || input.Filters != nil || input.ClearFilters ||
		input.ThreadID != nil || input.ThreadName != nil || input.Username != nil ||
		input.AvatarURL != nil || input.Buttons != nil ||
		input.Cleanup != nil || input.ClearCleanup
	if input.Reset && hasMutation {
		return errors.New("reset cannot be combined with other route overrides")
	}

	var template *Template
	if !input.Reset && hasTemplateChange && !input.ClearTemplate && input.Template != nil {
		validated, err := validateTemplate(*input.Template)
		if err != nil {
			return err
		}
		template = &validated
	}

	var filters *StreamFilters
	if !input.Reset && !input.ClearFilters && input.Filters != nil {
		validated, err := validateStreamFilters(*input.Filters)
		if err != nil {
			return err
		}
		filters = &validated
	}

	var threadID, threadName, username, avatarURL string
	if !input.Reset {
		if input.ThreadID != nil {
			value, err := normalizeThreadID(*input.ThreadID)
			if err != nil {
				return err
			}
			threadID = value
		}
		if input.ThreadName != nil {
			value, err := normalizeThreadName(*input.ThreadName)
			if err != nil {
				return err
			}
			threadName = value
		}
		if input.Username != nil {
			value, _, err := normalizeWebhookIdentity(*input.Username, "")
			if err != nil {
				return err
			}
			username = value
		}
		if input.AvatarURL != nil {
			_, value, err := normalizeWebhookIdentity("", *input.AvatarURL)
			if err != nil {
				return err
			}
			avatarURL = value
		}
	}

	var buttons []TemplateButton
	if !input.Reset && input.Buttons != nil {
		normalized, err := normalizeButtons(*input.Buttons)
		if err != nil {
			return err
		}
		buttons = normalized
	}

	var cleanup *CleanupSettings
	if !input.Reset && !input.ClearCleanup && input.Cleanup != nil {
		validated, err := validateCleanupSettings(*input.Cleanup)
		if err != nil {
			return err
		}
		cleanup = &validated
	}

	channelName := ""
	webhookLabel := ""
	err := a.mutateConfig(func(cfg *Config) error {
		channelIndex := channelIndexIn(cfg, channelID)
		if channelIndex < 0 {
			return errChannelNotFound
		}
		webhookIndex := webhookIndexIn(cfg, webhookID)
		if webhookIndex < 0 {
			return errDestinationNotFound
		}
		found := false
		for i := range cfg.Channels[channelIndex].Destinations {
			destination := &cfg.Channels[channelIndex].Destinations[i]
			if destination.WebhookID != webhookID {
				continue
			}
			found = true
			if input.Reset {
				destination.Template = nil
				destination.Filters = nil
				destination.ThreadID = ""
				destination.ThreadName = ""
				destination.Username = ""
				destination.AvatarURL = ""
				destination.Buttons = nil
				destination.Cleanup = nil
			} else {
				if hasTemplateChange {
					if input.ClearTemplate || input.Template == nil {
						destination.Template = nil
					} else {
						destination.Template = template
					}
				}
				if input.ClearFilters {
					destination.Filters = nil
				} else if input.Filters != nil {
					destination.Filters = filters
				}
				if input.ThreadID != nil {
					destination.ThreadID = threadID
				}
				if input.ThreadName != nil {
					destination.ThreadName = threadName
				}
				if input.Username != nil {
					destination.Username = username
				}
				if input.AvatarURL != nil {
					destination.AvatarURL = avatarURL
				}
				if input.Buttons != nil {
					destination.Buttons = buttons
				}
				if input.ClearCleanup {
					destination.Cleanup = nil
				} else if input.Cleanup != nil {
					destination.Cleanup = cleanup
				}
			}
			break
		}
		if !found {
			return errors.New("this streamer is not connected to that destination")
		}
		channelName = cfg.Channels[channelIndex].DisplayName
		webhookLabel = cfg.Webhooks[webhookIndex].Label
		return nil
	})
	if err != nil {
		return err
	}
	if input.Reset {
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Reset route overrides for %s → %s.", channelName, webhookLabel))
	} else {
		a.addActivity(deliveryLevelInfo, fmt.Sprintf("Updated route overrides for %s → %s.", channelName, webhookLabel))
	}
	return nil
}

func (a *App) AddWebhookInput(input WebhookInput) (Webhook, error) {
	validated, err := validateWebhookInput(input)
	if err != nil {
		return Webhook{}, err
	}

	var webhook Webhook
	err = a.mutateConfig(func(cfg *Config) error {
		for _, existing := range cfg.Webhooks {
			if strings.EqualFold(existing.Label, validated.Label) {
				return fmt.Errorf("a destination called %q already exists", validated.Label)
			}
			if existing.URL == validated.URL {
				return errors.New("that Discord webhook is already added")
			}
		}
		webhook = Webhook{
			ID:               newID(),
			Label:            validated.Label,
			URL:              validated.URL,
			Enabled:          validated.Enabled,
			RoleIDs:          validated.RoleIDs,
			Template:         validated.Template,
			Username:         validated.Username,
			AvatarURL:        validated.AvatarURL,
			ThreadID:         validated.ThreadID,
			Buttons:          validated.Buttons,
			UpdateSeconds:    validated.UpdateSeconds,
			Cleanup:          validated.Cleanup,
			ThreadName:       validated.ThreadName,
			MentionRules:     validated.MentionRules,
			TemplateVariants: validated.TemplateVariants,
			ViewerMilestones: validated.ViewerMilestones,
			UpdateOnChange:   validated.UpdateOnChange,
			ReminderMinutes:  validated.ReminderMinutes,
			ReminderTemplate: validated.ReminderTemplate,
		}
		firstWebhook := len(cfg.Webhooks) == 0
		cfg.Webhooks = append(cfg.Webhooks, webhook)
		if firstWebhook {
			for channelIndex := range cfg.Channels {
				if len(cfg.Channels[channelIndex].Destinations) == 0 {
					cfg.Channels[channelIndex].Destinations = []Destination{{WebhookID: webhook.ID}}
				}
			}
		}
		return nil
	})
	if err != nil {
		return Webhook{}, err
	}
	a.addActivity(deliveryLevelSuccess, "Added destination "+validated.Label+".")
	return webhook, nil
}

// UpdateWebhookInput replaces every editable field of a destination. Callers
// that only want to change one field must send the complete current values.
func (a *App) UpdateWebhookInput(id string, input WebhookInput) (Webhook, error) {
	validated, err := validateWebhookInput(input)
	if err != nil {
		return Webhook{}, err
	}

	var webhook Webhook
	wasEnabled := false
	urlChanged := false
	err = a.mutateConfig(func(cfg *Config) error {
		index := webhookIndexIn(cfg, id)
		if index < 0 {
			return errDestinationNotFound
		}
		for i, existing := range cfg.Webhooks {
			if i == index {
				continue
			}
			if strings.EqualFold(existing.Label, validated.Label) {
				return fmt.Errorf("a destination called %q already exists", validated.Label)
			}
			if existing.URL == validated.URL {
				return errors.New("that Discord webhook is already added")
			}
		}
		wasEnabled = cfg.Webhooks[index].Enabled
		urlChanged = cfg.Webhooks[index].URL != validated.URL
		cfg.Webhooks[index].Label = validated.Label
		cfg.Webhooks[index].URL = validated.URL
		cfg.Webhooks[index].Enabled = validated.Enabled
		cfg.Webhooks[index].RoleIDs = validated.RoleIDs
		cfg.Webhooks[index].Template = validated.Template
		cfg.Webhooks[index].Username = validated.Username
		cfg.Webhooks[index].AvatarURL = validated.AvatarURL
		cfg.Webhooks[index].ThreadID = validated.ThreadID
		cfg.Webhooks[index].Buttons = validated.Buttons
		cfg.Webhooks[index].UpdateSeconds = validated.UpdateSeconds
		cfg.Webhooks[index].Cleanup = validated.Cleanup
		cfg.Webhooks[index].ThreadName = validated.ThreadName
		cfg.Webhooks[index].MentionRules = validated.MentionRules
		cfg.Webhooks[index].TemplateVariants = validated.TemplateVariants
		cfg.Webhooks[index].ViewerMilestones = validated.ViewerMilestones
		cfg.Webhooks[index].UpdateOnChange = validated.UpdateOnChange
		cfg.Webhooks[index].ReminderMinutes = validated.ReminderMinutes
		cfg.Webhooks[index].ReminderTemplate = validated.ReminderTemplate
		if urlChanged || (validated.Enabled && !wasEnabled) {
			cfg.Webhooks[index].Invalid = false
			cfg.Webhooks[index].LastError = ""
			cfg.Webhooks[index].LastErrorAt = ""
			cfg.Webhooks[index].ConsecutiveFailures = 0
		}
		if urlChanged {
			for channelIndex := range cfg.Channels {
				for destinationIndex := range cfg.Channels[channelIndex].Destinations {
					if cfg.Channels[channelIndex].Destinations[destinationIndex].WebhookID == id {
						cfg.Channels[channelIndex].Destinations[destinationIndex].LastStreamID = ""
						cfg.Channels[channelIndex].Destinations[destinationIndex].LastPostedAt = ""
						cfg.Channels[channelIndex].Destinations[destinationIndex].RetryUntil = ""
						cfg.Channels[channelIndex].Destinations[destinationIndex].LiveMessage = nil
					}
				}
			}
		}
		webhook = cfg.Webhooks[index]
		return nil
	})
	if err != nil {
		return Webhook{}, err
	}
	a.addActivity(deliveryLevelInfo, "Updated destination "+validated.Label+".")
	if validated.Enabled && (!wasEnabled || urlChanged) {
		a.triggerCheckBestEffort()
	}
	return webhook, nil
}

func validateWebhookInput(input WebhookInput) (WebhookInput, error) {
	input.Label = strings.TrimSpace(input.Label)
	if input.Label == "" {
		return WebhookInput{}, errors.New("give this destination a label")
	}
	if len(input.Label) > 60 {
		return WebhookInput{}, errors.New("destination labels must be 60 characters or fewer")
	}
	webhookURL, err := normalizeWebhookURL(input.URL)
	if err != nil {
		return WebhookInput{}, err
	}
	roles, err := normalizeRoleIDs(input.RoleIDs)
	if err != nil {
		return WebhookInput{}, err
	}
	template, err := validateTemplate(input.Template)
	if err != nil {
		return WebhookInput{}, err
	}
	username, avatar, err := normalizeWebhookIdentity(input.Username, input.AvatarURL)
	if err != nil {
		return WebhookInput{}, err
	}
	threadID, err := normalizeThreadID(input.ThreadID)
	if err != nil {
		return WebhookInput{}, err
	}
	buttons, err := normalizeButtons(input.Buttons)
	if err != nil {
		return WebhookInput{}, err
	}
	cleanup, err := validateCleanupSettings(input.Cleanup)
	if err != nil {
		return WebhookInput{}, err
	}
	threadName, err := normalizeThreadName(input.ThreadName)
	if err != nil {
		return WebhookInput{}, err
	}
	var variants []TemplateVariant
	if len(input.TemplateVariants) > 0 {
		variants = make([]TemplateVariant, 0, len(input.TemplateVariants))
		for _, variant := range input.TemplateVariants {
			game := strings.TrimSpace(variant.Game)
			if game == "" {
				continue
			}
			if utf8.RuneCountInString(game) > 100 {
				return WebhookInput{}, errors.New("variant game names must be 100 characters or fewer")
			}
			validated, err := validateTemplate(variant.Template)
			if err != nil {
				return WebhookInput{}, fmt.Errorf("template for %s: %w", game, err)
			}
			variants = append(variants, TemplateVariant{Game: game, Template: validated})
		}
	}
	variants = normalizeTemplateVariants(variants, template)
	viewerMilestones := normalizeMilestones(input.ViewerMilestones)
	mentionRules := normalizeMentionRules(input.MentionRules)
	reminderMinutes := normalizeReminderMinutes(input.ReminderMinutes)
	var reminderTemplate *Template
	if reminderMinutes > 0 {
		if input.ReminderTemplate == nil {
			reminderTemplate = normalizeReminderTemplate(nil, reminderMinutes)
		} else {
			validated, err := validateTemplate(*input.ReminderTemplate)
			if err != nil {
				return WebhookInput{}, fmt.Errorf("reminder message: %w", err)
			}
			normalized := normalizeTemplate(validated)
			reminderTemplate = &normalized
		}
	}
	return WebhookInput{
		Label:            input.Label,
		URL:              webhookURL,
		RoleIDs:          roles,
		Enabled:          input.Enabled,
		Template:         template,
		Username:         username,
		AvatarURL:        avatar,
		ThreadID:         threadID,
		Buttons:          buttons,
		UpdateSeconds:    normalizeUpdateSeconds(input.UpdateSeconds),
		Cleanup:          cleanup,
		ThreadName:       threadName,
		MentionRules:     mentionRules,
		TemplateVariants: variants,
		ViewerMilestones: viewerMilestones,
		UpdateOnChange:   input.UpdateOnChange,
		ReminderMinutes:  reminderMinutes,
		ReminderTemplate: reminderTemplate,
	}, nil
}

func (a *App) RemoveWebhook(id string) error {
	label := ""
	err := a.mutateConfig(func(cfg *Config) error {
		index := webhookIndexIn(cfg, id)
		if index < 0 {
			return errDestinationNotFound
		}
		label = cfg.Webhooks[index].Label
		cfg.Webhooks = append(cfg.Webhooks[:index], cfg.Webhooks[index+1:]...)
		for channelIndex := range cfg.Channels {
			filtered := cfg.Channels[channelIndex].Destinations[:0]
			for _, destination := range cfg.Channels[channelIndex].Destinations {
				if destination.WebhookID != id {
					filtered = append(filtered, destination)
				}
			}
			cfg.Channels[channelIndex].Destinations = filtered
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Removed destination "+label+".")
	return nil
}
