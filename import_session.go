package main

import (
	"strings"
	"time"
)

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

// twitchImportSnapshotLocked returns the current view and releases twitchMu.
// The caller must hold twitchMu.
func (a *App) twitchImportSnapshotLocked(session *twitchImportSession) twitchImportView {
	view := a.twitchImportViewLocked(session)
	a.twitchMu.Unlock()
	return view
}
