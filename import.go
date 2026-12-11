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
	// request. The legacy /api/channels/bulk endpoint shares the same cap.
	bulkImportMaxLogins    = 2000
	bulkImportMaxTextBytes = 2 << 20
	bulkAddMaxLogins       = bulkImportMaxLogins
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

type bulkAddIssue struct {
	Login  string `json:"login"`
	Reason string `json:"reason"`
}

type bulkAddResponse struct {
	Added    int            `json:"added"`
	Assigned int            `json:"assigned"`
	Total    int            `json:"total"`
	Skipped  []bulkAddIssue `json:"skipped,omitempty"`
	Failed   []bulkAddIssue `json:"failed,omitempty"`
}

func (a *App) channelLogins() map[string]bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	logins := make(map[string]bool, len(a.cfg.Channels))
	for _, channel := range a.cfg.Channels {
		logins[strings.ToLower(channel.Login)] = true
	}
	return logins
}

// twitchImportViewLocked builds a client-safe view. Callers must hold
// a.twitchMu. It reads channels under a.mu; no code path locks these in the
// opposite order.
func (a *App) twitchImportViewLocked(session *twitchImportSession) twitchImportView {
	existing := a.channelLogins()
	view := twitchImportView{
		ID:              session.ID,
		Status:          session.Status,
		UserCode:        session.UserCode,
		VerificationURI: session.VerificationURI,
		Interval:        int(session.Interval / time.Second),
		Account:         session.Account,
		Total:           session.Total,
		Message:         session.Message,
	}
	if session.Status == twitchImportAuthorizing {
		view.Status = twitchImportPending
		view.Message = "Loading your follows…"
	}
	if view.Interval < 1 {
		view.Interval = 5
	}
	if !session.ExpiresAt.IsZero() {
		remaining := int(time.Until(session.ExpiresAt).Seconds())
		if remaining < 0 {
			remaining = 0
		}
		view.ExpiresIn = remaining
	}
	if session.Status == twitchImportReady {
		view.Follows = make([]twitchFollowView, 0, len(session.Follows))
		for _, follow := range session.Follows {
			view.Follows = append(view.Follows, twitchFollowView{
				Login:       follow.Login,
				DisplayName: follow.DisplayName,
				AvatarURL:   follow.AvatarURL,
				FollowedAt:  follow.FollowedAt,
				Added:       existing[strings.ToLower(follow.Login)],
			})
		}
	}
	return view
}

func (a *App) cleanupTwitchImportsLocked() {
	now := time.Now()
	for id, session := range a.twitchImports {
		if now.Sub(session.CreatedAt) > twitchImportSessionTTL {
			delete(a.twitchImports, id)
			continue
		}
		if !session.ExpiresAt.IsZero() && now.After(session.ExpiresAt.Add(5*time.Minute)) {
			delete(a.twitchImports, id)
		}
	}
	if len(a.twitchImports) < twitchImportMaxSessions {
		return
	}
	oldestID := ""
	var oldest time.Time
	for id, session := range a.twitchImports {
		if oldestID == "" || session.CreatedAt.Before(oldest) {
			oldestID = id
			oldest = session.CreatedAt
		}
	}
	if oldestID != "" {
		delete(a.twitchImports, oldestID)
	}
}

// StartTwitchImport begins the device-code sign-in. Tokens are held in memory
// only and are discarded once the follows list has been fetched.
func (a *App) StartTwitchImport(ctx context.Context) (twitchImportView, error) {
	clientID := twitchOAuthClientID()
	if clientID == "" {
		return twitchImportView{}, errors.New("Twitch import is not configured in this build")
	}
	start, err := startTwitchDeviceFlow(ctx, clientID)
	if err != nil {
		return twitchImportView{}, err
	}

	now := time.Now()
	session := &twitchImportSession{
		ID:              newID(),
		DeviceCode:      start.DeviceCode,
		UserCode:        start.UserCode,
		VerificationURI: start.VerificationURI,
		Interval:        time.Duration(start.Interval) * time.Second,
		ExpiresAt:       now.Add(time.Duration(start.ExpiresIn) * time.Second),
		NextPoll:        now.Add(time.Duration(start.Interval) * time.Second),
		CreatedAt:       now,
		Status:          twitchImportPending,
	}

	a.twitchMu.Lock()
	defer a.twitchMu.Unlock()
	a.cleanupTwitchImportsLocked()
	a.twitchImports[session.ID] = session
	return a.twitchImportViewLocked(session), nil
}

// twitchImportSnapshotLocked returns the current view and releases twitchMu.
// The caller must hold twitchMu.
func (a *App) twitchImportSnapshotLocked(session *twitchImportSession) twitchImportView {
	view := a.twitchImportViewLocked(session)
	a.twitchMu.Unlock()
	return view
}

// PollTwitchImport checks the device-code grant and, once authorized, loads the
// account's followed channels. It is safe to call repeatedly.
func (a *App) PollTwitchImport(ctx context.Context, id string) (twitchImportView, error) {
	clientID := twitchOAuthClientID()
	if clientID == "" {
		return twitchImportView{}, errors.New("Twitch import is not configured in this build")
	}

	a.twitchMu.Lock()
	session := a.twitchImports[id]
	if session == nil {
		a.twitchMu.Unlock()
		return twitchImportView{}, errors.New("this Twitch import expired. Start again")
	}
	now := time.Now()
	if session.Status == twitchImportPending && now.After(session.ExpiresAt) {
		session.Status = twitchImportExpired
		session.Message = "The sign-in code expired. Start again."
	}
	if session.Polling || session.Status != twitchImportPending || now.Before(session.NextPoll) {
		return a.twitchImportSnapshotLocked(session), nil
	}
	session.Polling = true
	deviceCode := session.DeviceCode
	a.twitchMu.Unlock()

	token, state, retryable, err := pollTwitchDeviceToken(ctx, clientID, deviceCode)

	a.twitchMu.Lock()
	if a.twitchImports[id] != session {
		a.twitchMu.Unlock()
		return twitchImportView{ID: id, Status: twitchImportExpired, Message: "This import was cancelled."}, nil
	}
	session.Polling = false
	if err != nil {
		session.Message = err.Error()
		if retryable {
			session.NextPoll = time.Now().Add(session.Interval)
		} else {
			session.Status = twitchImportError
		}
		return a.twitchImportSnapshotLocked(session), nil
	}

	switch state {
	case twitchPollPending:
		session.Message = ""
		session.NextPoll = time.Now().Add(session.Interval)
	case twitchPollSlowDown:
		session.Interval += 5 * time.Second
		session.NextPoll = time.Now().Add(session.Interval)
	case twitchPollExpired:
		session.Status = twitchImportExpired
		session.Message = "The sign-in code expired. Start again."
	case twitchPollDenied:
		session.Status = twitchImportDenied
		session.Message = "Twitch sign-in was cancelled."
	default:
		session.Status = twitchImportAuthorizing
		session.Message = "Loading your follows…"
		session.DeviceCode = ""
		session.UserCode = ""
	}
	if session.Status != twitchImportAuthorizing {
		return a.twitchImportSnapshotLocked(session), nil
	}
	a.twitchMu.Unlock()

	user, fetchErr := fetchTwitchHelixUser(ctx, clientID, token.AccessToken)
	var follows []twitchHelixFollow
	var total int
	if fetchErr == nil {
		follows, total, fetchErr = fetchTwitchHelixFollows(ctx, clientID, token.AccessToken, user.ID)
	}
	var profiles map[string]twitchHelixUser
	if fetchErr == nil {
		logins := make([]string, 0, len(follows))
		seen := make(map[string]bool, len(follows))
		for _, follow := range follows {
			login := strings.ToLower(strings.TrimSpace(follow.BroadcasterLogin))
			if login == "" || seen[login] {
				continue
			}
			seen[login] = true
			logins = append(logins, login)
		}
		profiles = fetchTwitchHelixProfiles(ctx, clientID, token.AccessToken, logins)
	}
	token.AccessToken = ""
	token.RefreshToken = ""

	a.twitchMu.Lock()
	defer a.twitchMu.Unlock()
	if a.twitchImports[id] != session {
		return twitchImportView{ID: id, Status: twitchImportExpired, Message: "This import was cancelled."}, nil
	}
	if fetchErr != nil {
		session.Status = twitchImportError
		session.Message = fetchErr.Error()
		return a.twitchImportViewLocked(session), nil
	}

	records := make([]twitchFollowRecord, 0, len(follows))
	seen := make(map[string]bool, len(follows))
	for _, follow := range follows {
		login := strings.ToLower(strings.TrimSpace(follow.BroadcasterLogin))
		if login == "" || seen[login] {
			continue
		}
		seen[login] = true
		record := twitchFollowRecord{
			Login:       login,
			DisplayName: strings.TrimSpace(follow.BroadcasterName),
			FollowedAt:  follow.FollowedAt,
		}
		if record.DisplayName == "" {
			record.DisplayName = login
		}
		if profile, ok := profiles[login]; ok {
			if name := strings.TrimSpace(profile.DisplayName); name != "" {
				record.DisplayName = name
			}
			record.AvatarURL = profile.ProfileImageURL
		}
		records = append(records, record)
	}
	accountName := strings.TrimSpace(user.DisplayName)
	if accountName == "" {
		accountName = user.Login
	}
	session.Account = &twitchAccountView{
		Login:       user.Login,
		DisplayName: accountName,
		AvatarURL:   user.ProfileImageURL,
	}
	session.Follows = records
	session.Total = total
	if session.Total < len(records) {
		session.Total = len(records)
	}
	session.Status = twitchImportReady
	session.Message = ""
	return a.twitchImportViewLocked(session), nil
}

// ImportTwitchFollows adds the selected follows in one config write. The
// in-memory token is already gone; the cached follows drive display names and
// avatars.
func (a *App) ImportTwitchFollows(id string, logins []string) (bulkAddResponse, error) {
	a.twitchMu.Lock()
	session := a.twitchImports[id]
	if session == nil || session.Status != twitchImportReady {
		a.twitchMu.Unlock()
		return bulkAddResponse{}, errors.New("this Twitch import is not ready. Connect Twitch again")
	}
	records := make(map[string]twitchFollowRecord, len(session.Follows))
	for _, record := range session.Follows {
		records[strings.ToLower(record.Login)] = record
	}
	a.twitchMu.Unlock()

	if len(logins) == 0 {
		return bulkAddResponse{}, errors.New("choose at least one streamer")
	}
	if len(logins) > twitchImportMaxSelection {
		return bulkAddResponse{}, fmt.Errorf("import at most %d streamers at a time", twitchImportMaxSelection)
	}

	result := bulkAddResponse{}
	selected := make([]twitchFollowRecord, 0, len(logins))
	seen := make(map[string]bool, len(logins))
	for _, raw := range logins {
		login, err := normalizeTwitchLogin(raw)
		if err != nil {
			result.Failed = append(result.Failed, bulkAddIssue{Login: raw, Reason: err.Error()})
			continue
		}
		if seen[login] {
			continue
		}
		seen[login] = true
		record, ok := records[login]
		if !ok {
			result.Skipped = append(result.Skipped, bulkAddIssue{Login: login, Reason: "not in your Twitch follows"})
			continue
		}
		selected = append(selected, record)
	}
	if len(selected) == 0 {
		return result, errors.New("none of the selected streamers are in your Twitch follows")
	}

	a.mu.Lock()
	originalLen := len(a.cfg.Channels)
	addedIDs := make([]string, 0, len(selected))
	added := 0
	for _, record := range selected {
		if a.channelByLoginLocked(record.Login) != nil {
			result.Skipped = append(result.Skipped, bulkAddIssue{Login: record.Login, Reason: "already added"})
			continue
		}
		channel := Channel{
			ID:          newID(),
			Login:       record.Login,
			DisplayName: record.DisplayName,
			AvatarURL:   record.AvatarURL,
			Enabled:     true,
		}
		if len(a.cfg.Webhooks) == 1 {
			channel.Destinations = []Destination{{WebhookID: a.cfg.Webhooks[0].ID}}
		}
		a.cfg.Channels = append(a.cfg.Channels, channel)
		addedIDs = append(addedIDs, channel.ID)
		added++
	}
	var persistErr error
	if added > 0 {
		persistErr = a.persistLocked()
	}
	if persistErr != nil {
		a.cfg.Channels = a.cfg.Channels[:originalLen]
		for _, channelID := range addedIDs {
			delete(a.statuses, channelID)
		}
		a.mu.Unlock()
		return bulkAddResponse{}, persistErr
	}
	a.mu.Unlock()

	result.Added = added
	if added > 0 {
		a.addActivity("success", fmt.Sprintf("Imported %d streamer%s from Twitch.", added, pluralSuffix(added)))
		if a.enableAutoCheck {
			a.RequestCheck()
		}
	}

	a.twitchMu.Lock()
	delete(a.twitchImports, id)
	a.twitchMu.Unlock()
	return result, nil
}

func (a *App) CancelTwitchImport(id string) {
	a.twitchMu.Lock()
	delete(a.twitchImports, id)
	a.twitchMu.Unlock()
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

// ImportChannelsRequest is the HTTP boundary shape for imports. Merging the
// structured login list with the pasted blob happens here, not in handlers.
func (a *App) ImportChannelsRequest(ctx context.Context, request importChannelsRequest) (bulkAddResponse, error) {
	raw := append([]string(nil), request.Logins...)
	if strings.TrimSpace(request.Text) != "" {
		raw = append(raw, request.Text)
	}
	return a.ImportChannels(ctx, raw, request.WebhookIDs)
}

// ImportChannels parses a pasted list or saved HTML, validates the logins in
// batched GraphQL requests, and appends the new channels in one config write.
func (a *App) ImportChannels(ctx context.Context, raw []string, webhookIDs []string) (bulkAddResponse, error) {
	entries, err := parseImportLogins(raw)
	if err != nil {
		return bulkAddResponse{}, err
	}
	if len(entries) == 0 {
		return bulkAddResponse{}, errors.New("enter at least one Twitch username")
	}

	result := bulkAddResponse{}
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
			result.Failed = append(result.Failed, bulkAddIssue{Login: strings.TrimSpace(entry), Reason: err.Error()})
			continue
		}
		if seenLogins[login] {
			continue
		}
		if isReservedTwitchLogin(login) {
			result.Failed = append(result.Failed, bulkAddIssue{Login: login, Reason: "that is a Twitch page, not a channel"})
			continue
		}
		seenLogins[login] = true
		candidates = append(candidates, login)
	}
	if len(candidates) > bulkImportMaxLogins {
		return bulkAddResponse{}, fmt.Errorf("import at most %d streamers at a time", bulkImportMaxLogins)
	}
	if len(candidates) == 0 {
		if len(result.Failed) > 0 {
			return result, errors.New("none of those look like Twitch usernames")
		}
		return result, errors.New("enter at least one Twitch username")
	}

	assignedWebhooks, autoAssign, err := a.importDestinations(webhookIDs)
	if err != nil {
		return bulkAddResponse{}, err
	}

	existing := a.channelLogins()
	pending := make([]string, 0, len(candidates))
	for _, login := range candidates {
		if existing[login] {
			result.Skipped = append(result.Skipped, bulkAddIssue{Login: login, Reason: "already added"})
			continue
		}
		pending = append(pending, login)
	}

	if len(pending) > 0 {
		fetched := fetchTwitchChannelsBatchContext(ctx, pending)

		a.mu.Lock()
		originalLen := len(a.cfg.Channels)
		addedIDs := make([]string, 0, len(pending))
		added := 0
		assigned := 0
		for _, login := range pending {
			outcome := fetched.Lookup(login)
			if outcome.Err != nil {
				reason := outcome.Err.Error()
				if errors.Is(outcome.Err, context.Canceled) || errors.Is(outcome.Err, context.DeadlineExceeded) {
					reason = "the import was cancelled"
				}
				result.Failed = append(result.Failed, bulkAddIssue{Login: login, Reason: reason})
				continue
			}
			if outcome.User == nil {
				result.Failed = append(result.Failed, bulkAddIssue{Login: login, Reason: errTwitchChannelNotFound.Error()})
				continue
			}
			if a.channelByLoginLocked(login) != nil {
				result.Skipped = append(result.Skipped, bulkAddIssue{Login: login, Reason: "already added"})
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
			} else if autoAssign {
				channel.Destinations = []Destination{{WebhookID: a.cfg.Webhooks[0].ID}}
			}
			if len(channel.Destinations) > 0 {
				assigned++
			}
			a.cfg.Channels = append(a.cfg.Channels, channel)
			a.statuses[channel.ID] = statusFromUser(outcome.User, time.Now())
			addedIDs = append(addedIDs, channel.ID)
			added++
		}
		var persistErr error
		if added > 0 {
			persistErr = a.persistLocked()
		}
		if persistErr != nil {
			a.cfg.Channels = a.cfg.Channels[:originalLen]
			for _, channelID := range addedIDs {
				delete(a.statuses, channelID)
			}
			a.mu.Unlock()
			return bulkAddResponse{}, persistErr
		}
		a.mu.Unlock()

		result.Added = added
		result.Assigned = assigned
	}

	result.Total = result.Added + len(result.Skipped) + len(result.Failed)
	if result.Added > 0 {
		a.addActivity("success", fmt.Sprintf("Imported %d streamer%s from a list.", result.Added, pluralSuffix(result.Added)))
		if a.enableAutoCheck {
			a.RequestCheck()
		}
	}
	return result, nil
}
