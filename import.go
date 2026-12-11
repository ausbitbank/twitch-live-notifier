package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	twitchImportPending     = "pending"
	twitchImportAuthorizing = "authorizing"
	twitchImportReady       = "ready"
	twitchImportExpired     = "expired"
	twitchImportDenied      = "denied"
	twitchImportError       = "error"

	twitchImportSessionTTL   = 30 * time.Minute
	twitchImportMaxSessions  = 5
	twitchImportMaxSelection = 1000

	// bulkImportMaxLogins and bulkImportMaxTextBytes bound a single import
	// request.
	bulkImportMaxLogins    = 2000
	bulkImportMaxTextBytes = 2 << 20
)

type twitchAccountView struct {
	Login       string `json:"login"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

type twitchFollowView struct {
	Login       string `json:"login"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	FollowedAt  string `json:"followed_at,omitempty"`
	Added       bool   `json:"added"`
}

type twitchFollowRecord struct {
	Login       string
	DisplayName string
	AvatarURL   string
	FollowedAt  string
}

type twitchImportView struct {
	ID              string             `json:"id"`
	Status          string             `json:"status"`
	UserCode        string             `json:"user_code,omitempty"`
	VerificationURI string             `json:"verification_uri,omitempty"`
	ExpiresIn       int                `json:"expires_in,omitempty"`
	Interval        int                `json:"interval,omitempty"`
	Account         *twitchAccountView `json:"account,omitempty"`
	Follows         []twitchFollowView `json:"follows,omitempty"`
	Total           int                `json:"total,omitempty"`
	Message         string             `json:"message,omitempty"`
}

type twitchImportSession struct {
	ID              string
	DeviceCode      string
	UserCode        string
	VerificationURI string
	Interval        time.Duration
	ExpiresAt       time.Time
	NextPoll        time.Time
	CreatedAt       time.Time
	Status          string
	Message         string
	Polling         bool
	Account         *twitchAccountView
	Follows         []twitchFollowRecord
	Total           int
}

type importIssue struct {
	Login  string `json:"login"`
	Reason string `json:"reason"`
}

type importResponse struct {
	Added    int           `json:"added"`
	Assigned int           `json:"assigned"`
	Total    int           `json:"total"`
	Skipped  []importIssue `json:"skipped,omitempty"`
	Failed   []importIssue `json:"failed,omitempty"`
}

// importDestinations resolves the requested destinations. An empty request
// keeps the historical single-webhook auto-assign behavior.
func (a *App) importDestinations(webhookIDs []string) ([]string, bool, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if len(webhookIDs) == 0 {
		if len(a.cfg.Webhooks) == 1 {
			return nil, true, nil
		}
		return nil, false, nil
	}

	selected := make([]string, 0, len(webhookIDs))
	seen := make(map[string]bool, len(webhookIDs))
	for _, webhookID := range webhookIDs {
		webhookID = strings.TrimSpace(webhookID)
		if webhookID == "" || seen[webhookID] {
			continue
		}
		seen[webhookID] = true
		if a.webhookIndexLocked(webhookID) < 0 {
			return nil, false, fmt.Errorf("destination %q was not found", webhookID)
		}
		selected = append(selected, webhookID)
	}
	if len(selected) == 0 {
		return nil, false, errors.New("choose at least one destination")
	}
	return selected, false, nil
}

// importChannelsFromRequest is the HTTP boundary shape for imports. Merging the
// structured login list with the pasted blob happens here, not in handlers.
func (a *App) importChannelsFromRequest(ctx context.Context, request importChannelsRequest) (importResponse, error) {
	raw := append([]string(nil), request.Logins...)
	if strings.TrimSpace(request.Text) != "" {
		raw = append(raw, request.Text)
	}
	return a.ImportChannels(ctx, raw, request.WebhookIDs)
}

// ImportChannels parses a pasted list or saved HTML, validates the logins in
// batched GraphQL requests, and appends the new channels in one config write.
func (a *App) ImportChannels(ctx context.Context, raw []string, webhookIDs []string) (importResponse, error) {
	entries, err := parseImportLogins(raw)
	if err != nil {
		return importResponse{}, err
	}
	if len(entries) == 0 {
		return importResponse{}, errors.New("enter at least one Twitch username")
	}

	result := importResponse{}
	candidates := make([]string, 0, len(entries))
	seenLogins := make(map[string]bool, len(entries))
	seenInvalid := make(map[string]bool, len(entries))
	for _, entry := range entries {
		login, err := normalizeTwitchLogin(entry)
		if err != nil {
			key := strings.ToLower(strings.TrimSpace(entry))
			if key == "" || seenInvalid[key] {
				continue
			}
			seenInvalid[key] = true
			result.Failed = append(result.Failed, importIssue{Login: strings.TrimSpace(entry), Reason: err.Error()})
			continue
		}
		if seenLogins[login] {
			continue
		}
		if isReservedTwitchLogin(login) {
			result.Failed = append(result.Failed, importIssue{Login: login, Reason: "that is a Twitch page, not a channel"})
			continue
		}
		seenLogins[login] = true
		candidates = append(candidates, login)
	}
	if len(candidates) > bulkImportMaxLogins {
		return importResponse{}, fmt.Errorf("import at most %d streamers at a time", bulkImportMaxLogins)
	}
	if len(candidates) == 0 {
		if len(result.Failed) > 0 {
			return result, errors.New("none of those look like Twitch usernames")
		}
		return result, errors.New("enter at least one Twitch username")
	}

	assignedWebhooks, autoAssign, err := a.importDestinations(webhookIDs)
	if err != nil {
		return importResponse{}, err
	}

	existing := a.channelLogins()
	pending := make([]string, 0, len(candidates))
	for _, login := range candidates {
		if existing[login] {
			result.Skipped = append(result.Skipped, importIssue{Login: login, Reason: "already added"})
			continue
		}
		pending = append(pending, login)
	}

	if len(pending) > 0 {
		fetched := fetchTwitchChannelsBatch(ctx, pending)

		added := 0
		assigned := 0
		err := a.mutateState(func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
			for _, login := range pending {
				outcome := fetched.Lookup(login)
				if outcome.Err != nil {
					reason := outcome.Err.Error()
					if errors.Is(outcome.Err, context.Canceled) || errors.Is(outcome.Err, context.DeadlineExceeded) {
						reason = "the import was cancelled"
					}
					result.Failed = append(result.Failed, importIssue{Login: login, Reason: reason})
					continue
				}
				if outcome.User == nil {
					result.Failed = append(result.Failed, importIssue{Login: login, Reason: errTwitchChannelNotFound.Error()})
					continue
				}
				if channelByLoginIn(cfg, login) != nil {
					result.Skipped = append(result.Skipped, importIssue{Login: login, Reason: "already added"})
					continue
				}
				channel := Channel{
					ID:          newID(),
					Login:       login,
					DisplayName: displayNameFor(outcome.User, login),
					AvatarURL:   outcome.User.ProfileImageURL,
					BannerURL:   outcome.User.BannerImageURL,
					Enabled:     true,
				}
				if len(assignedWebhooks) > 0 {
					channel.Destinations = make([]Destination, 0, len(assignedWebhooks))
					for _, webhookID := range assignedWebhooks {
						channel.Destinations = append(channel.Destinations, Destination{WebhookID: webhookID})
					}
				} else if autoAssign && len(cfg.Webhooks) > 0 {
					channel.Destinations = []Destination{{WebhookID: cfg.Webhooks[0].ID}}
				}
				if len(channel.Destinations) > 0 {
					assigned++
				}
				cfg.Channels = append(cfg.Channels, channel)
				statuses[channel.ID] = statusFromUser(outcome.User, time.Now())
				added++
			}
			return added > 0, nil
		})
		if err != nil {
			return importResponse{}, err
		}

		result.Added = added
		result.Assigned = assigned
	}

	result.Total = result.Added + len(result.Skipped) + len(result.Failed)
	if result.Added > 0 {
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("Imported %d streamer%s from a list.", result.Added, pluralSuffix(result.Added)))
		a.triggerCheckBestEffort()
	}
	return result, nil
}
