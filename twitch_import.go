package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
func (a *App) ImportTwitchFollows(id string, logins []string) (importResponse, error) {
	a.twitchMu.Lock()
	session := a.twitchImports[id]
	if session == nil || session.Status != twitchImportReady {
		a.twitchMu.Unlock()
		return importResponse{}, errors.New("this Twitch import is not ready. Connect Twitch again")
	}
	records := make(map[string]twitchFollowRecord, len(session.Follows))
	for _, record := range session.Follows {
		records[strings.ToLower(record.Login)] = record
	}
	a.twitchMu.Unlock()

	if len(logins) == 0 {
		return importResponse{}, errors.New("choose at least one streamer")
	}
	if len(logins) > twitchImportMaxSelection {
		return importResponse{}, fmt.Errorf("import at most %d streamers at a time", twitchImportMaxSelection)
	}

	result := importResponse{}
	selected := make([]twitchFollowRecord, 0, len(logins))
	seen := make(map[string]bool, len(logins))
	for _, raw := range logins {
		login, err := normalizeTwitchLogin(raw)
		if err != nil {
			result.Failed = append(result.Failed, importIssue{Login: raw, Reason: err.Error()})
			continue
		}
		if seen[login] {
			continue
		}
		seen[login] = true
		record, ok := records[login]
		if !ok {
			result.Skipped = append(result.Skipped, importIssue{Login: login, Reason: "not in your Twitch follows"})
			continue
		}
		selected = append(selected, record)
	}
	if len(selected) == 0 {
		return result, errors.New("none of the selected streamers are in your Twitch follows")
	}

	added := 0
	err := a.mutateState(func(cfg *Config, _ map[string]ChannelStatus) (bool, error) {
		for _, record := range selected {
			if channelByLoginIn(cfg, record.Login) != nil {
				result.Skipped = append(result.Skipped, importIssue{Login: record.Login, Reason: "already added"})
				continue
			}
			channel := Channel{
				ID:          newID(),
				Login:       record.Login,
				DisplayName: record.DisplayName,
				AvatarURL:   record.AvatarURL,
				Enabled:     true,
			}
			if len(cfg.Webhooks) == 1 {
				channel.Destinations = []Destination{{WebhookID: cfg.Webhooks[0].ID}}
			}
			cfg.Channels = append(cfg.Channels, channel)
			added++
		}
		return added > 0, nil
	})
	if err != nil {
		return importResponse{}, err
	}

	result.Added = added
	if added > 0 {
		a.addActivity(deliveryLevelSuccess, fmt.Sprintf("Imported %d streamer%s from Twitch.", added, pluralSuffix(added)))
		a.triggerCheckBestEffort()
	}

	a.twitchMu.Lock()
	delete(a.twitchImports, id)
	a.twitchMu.Unlock()
	return result, nil
}

// CancelTwitchImport removes a session and reports whether it existed.
func (a *App) CancelTwitchImport(id string) bool {
	a.twitchMu.Lock()
	defer a.twitchMu.Unlock()
	if _, ok := a.twitchImports[id]; !ok {
		return false
	}
	delete(a.twitchImports, id)
	return true
}
