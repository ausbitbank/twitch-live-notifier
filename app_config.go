package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (a *App) SetChannelFilters(id string, filters StreamFilters) error {
	validated, err := validateStreamFilters(filters)
	if err != nil {
		return err
	}

	a.mu.Lock()
	index := a.channelIndexLocked(id)
	if index < 0 {
		a.mu.Unlock()
		return errors.New("streamer not found")
	}
	a.cfg.Channels[index].Filters = validated
	name := a.cfg.Channels[index].DisplayName
	err = a.persistLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Updated filters for "+name+".")
	if a.enableAutoCheck {
		a.StartCheck()
	}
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
	if a.enableAutoCheck {
		a.StartCheck()
	}
	return channel, nil
}

func (a *App) RemoveChannel(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.channelIndexLocked(id)
	if index < 0 {
		return errors.New("streamer not found")
	}
	name := a.cfg.Channels[index].DisplayName
	a.cfg.Channels = append(a.cfg.Channels[:index], a.cfg.Channels[index+1:]...)
	delete(a.statuses, id)
	err := a.persistLocked()
	if err == nil {
		a.addActivityLocked(deliveryLevelInfo, "Removed "+name+".")
	}
	return err
}

func (a *App) SetChannelEnabled(id string, enabled bool) error {
	a.mu.Lock()
	index := a.channelIndexLocked(id)
	if index < 0 {
		a.mu.Unlock()
		return errors.New("streamer not found")
	}
	a.cfg.Channels[index].Enabled = enabled
	name := a.cfg.Channels[index].DisplayName
	err := a.persistLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	message := "Paused " + name + "."
	if enabled {
		message = "Resumed " + name + "."
	}
	a.addActivity(deliveryLevelInfo, message)
	if enabled && a.enableAutoCheck {
		a.StartCheck()
	}
	return nil
}

func (a *App) SetChannelDiscordID(id, rawDiscordID string) error {
	discordID, err := normalizeDiscordID(rawDiscordID)
	if err != nil {
		return err
	}

	a.mu.Lock()
	index := a.channelIndexLocked(id)
	if index < 0 {
		a.mu.Unlock()
		return errors.New("streamer not found")
	}
	if a.cfg.Channels[index].DiscordID == discordID {
		a.mu.Unlock()
		return nil
	}
	a.cfg.Channels[index].DiscordID = discordID
	name := a.cfg.Channels[index].DisplayName
	err = a.persistLocked()
	a.mu.Unlock()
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
	a.mu.Lock()
	index := a.channelIndexLocked(channelID)
	if index < 0 {
		a.mu.Unlock()
		return errors.New("streamer not found")
	}

	existing := make(map[string]Destination)
	for _, destination := range a.cfg.Channels[index].Destinations {
		existing[destination.WebhookID] = destination
	}
	selected := make(map[string]bool, len(webhookIDs))
	destinations := make([]Destination, 0, len(webhookIDs))
	added := false
	for _, webhookID := range webhookIDs {
		if selected[webhookID] || a.webhookIndexLocked(webhookID) < 0 {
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
	name := a.cfg.Channels[index].DisplayName
	a.cfg.Channels[index].Destinations = destinations
	err := a.persistLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.addActivity(deliveryLevelInfo, "Updated destinations for "+name+".")
	if added && a.enableAutoCheck {
		a.StartCheck()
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

	a.mu.Lock()
	channelIndex := a.channelIndexLocked(channelID)
	if channelIndex < 0 {
		a.mu.Unlock()
		return errors.New("streamer not found")
	}
	webhookIndex := a.webhookIndexLocked(webhookID)
	if webhookIndex < 0 {
		a.mu.Unlock()
		return errors.New("destination not found")
	}
	found := false
	for i := range a.cfg.Channels[channelIndex].Destinations {
		destination := &a.cfg.Channels[channelIndex].Destinations[i]
		if destination.WebhookID != webhookID {
			continue
		}
		destination.Template = validated
		found = true
		break
	}
	if !found {
		a.mu.Unlock()
		return errors.New("this streamer is not connected to that destination")
	}
	channelName := a.cfg.Channels[channelIndex].DisplayName
	webhookLabel := a.cfg.Webhooks[webhookIndex].Label
	err := a.persistLocked()
	a.mu.Unlock()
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

func (a *App) AddWebhookInput(input WebhookInput) (Webhook, error) {
	validated, err := validateWebhookInput(input)
	if err != nil {
		return Webhook{}, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	for _, webhook := range a.cfg.Webhooks {
		if strings.EqualFold(webhook.Label, validated.Label) {
			return Webhook{}, fmt.Errorf("a destination called %q already exists", validated.Label)
		}
		if webhook.URL == validated.URL {
			return Webhook{}, errors.New("that Discord webhook is already added")
		}
	}
	webhook := Webhook{
		ID:            newID(),
		Label:         validated.Label,
		URL:           validated.URL,
		Enabled:       validated.Enabled,
		RoleIDs:       validated.RoleIDs,
		Template:      validated.Template,
		Username:      validated.Username,
		AvatarURL:     validated.AvatarURL,
		ThreadID:      validated.ThreadID,
		Buttons:       validated.Buttons,
		UpdateSeconds: validated.UpdateSeconds,
		Cleanup:       validated.Cleanup,
	}
	firstWebhook := len(a.cfg.Webhooks) == 0
	a.cfg.Webhooks = append(a.cfg.Webhooks, webhook)
	if firstWebhook {
		for channelIndex := range a.cfg.Channels {
			if len(a.cfg.Channels[channelIndex].Destinations) == 0 {
				a.cfg.Channels[channelIndex].Destinations = []Destination{{WebhookID: webhook.ID}}
			}
		}
	}
	if err := a.persistLocked(); err != nil {
		return Webhook{}, err
	}
	a.addActivityLocked(deliveryLevelSuccess, "Added destination "+validated.Label+".")
	return webhook, nil
}

// UpdateWebhookInput replaces every editable field of a destination. Callers
// that only want to change one field must send the complete current values.
func (a *App) UpdateWebhookInput(id string, input WebhookInput) (Webhook, error) {
	validated, err := validateWebhookInput(input)
	if err != nil {
		return Webhook{}, err
	}

	a.mu.Lock()
	index := a.webhookIndexLocked(id)
	if index < 0 {
		a.mu.Unlock()
		return Webhook{}, errors.New("destination not found")
	}
	for i, webhook := range a.cfg.Webhooks {
		if i == index {
			continue
		}
		if strings.EqualFold(webhook.Label, validated.Label) {
			a.mu.Unlock()
			return Webhook{}, fmt.Errorf("a destination called %q already exists", validated.Label)
		}
		if webhook.URL == validated.URL {
			a.mu.Unlock()
			return Webhook{}, errors.New("that Discord webhook is already added")
		}
	}

	wasEnabled := a.cfg.Webhooks[index].Enabled
	urlChanged := a.cfg.Webhooks[index].URL != validated.URL
	a.cfg.Webhooks[index].Label = validated.Label
	a.cfg.Webhooks[index].URL = validated.URL
	a.cfg.Webhooks[index].Enabled = validated.Enabled
	a.cfg.Webhooks[index].RoleIDs = validated.RoleIDs
	a.cfg.Webhooks[index].Template = validated.Template
	a.cfg.Webhooks[index].Username = validated.Username
	a.cfg.Webhooks[index].AvatarURL = validated.AvatarURL
	a.cfg.Webhooks[index].ThreadID = validated.ThreadID
	a.cfg.Webhooks[index].Buttons = validated.Buttons
	a.cfg.Webhooks[index].UpdateSeconds = validated.UpdateSeconds
	a.cfg.Webhooks[index].Cleanup = validated.Cleanup
	if urlChanged || (validated.Enabled && !wasEnabled) {
		a.cfg.Webhooks[index].Invalid = false
		a.cfg.Webhooks[index].LastError = ""
		a.cfg.Webhooks[index].LastErrorAt = ""
		a.cfg.Webhooks[index].ConsecutiveFailures = 0
	}
	if urlChanged {
		for channelIndex := range a.cfg.Channels {
			for destinationIndex := range a.cfg.Channels[channelIndex].Destinations {
				if a.cfg.Channels[channelIndex].Destinations[destinationIndex].WebhookID == id {
					a.cfg.Channels[channelIndex].Destinations[destinationIndex].LastStreamID = ""
					a.cfg.Channels[channelIndex].Destinations[destinationIndex].LastPostedAt = ""
					a.cfg.Channels[channelIndex].Destinations[destinationIndex].RetryUntil = ""
					a.cfg.Channels[channelIndex].Destinations[destinationIndex].LiveMessage = nil
				}
			}
		}
	}
	if err := a.persistLocked(); err != nil {
		a.mu.Unlock()
		return Webhook{}, err
	}
	webhook := a.cfg.Webhooks[index]
	a.mu.Unlock()
	a.addActivity(deliveryLevelInfo, "Updated destination "+validated.Label+".")
	if validated.Enabled && (!wasEnabled || urlChanged) && a.enableAutoCheck {
		a.StartCheck()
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
	return WebhookInput{
		Label:         input.Label,
		URL:           webhookURL,
		RoleIDs:       roles,
		Enabled:       input.Enabled,
		Template:      template,
		Username:      username,
		AvatarURL:     avatar,
		ThreadID:      threadID,
		Buttons:       buttons,
		UpdateSeconds: normalizeUpdateSeconds(input.UpdateSeconds),
		Cleanup:       cleanup,
	}, nil
}

func (a *App) RemoveWebhook(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.webhookIndexLocked(id)
	if index < 0 {
		return errors.New("destination not found")
	}
	label := a.cfg.Webhooks[index].Label
	a.cfg.Webhooks = append(a.cfg.Webhooks[:index], a.cfg.Webhooks[index+1:]...)
	for channelIndex := range a.cfg.Channels {
		filtered := a.cfg.Channels[channelIndex].Destinations[:0]
		for _, destination := range a.cfg.Channels[channelIndex].Destinations {
			if destination.WebhookID != id {
				filtered = append(filtered, destination)
			}
		}
		a.cfg.Channels[channelIndex].Destinations = filtered
	}
	err := a.persistLocked()
	if err == nil {
		a.addActivityLocked(deliveryLevelInfo, "Removed destination "+label+".")
	}
	return err
}
