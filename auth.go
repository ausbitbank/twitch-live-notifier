package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

func hashDashboardToken(token string) string {
	sum := sha256.Sum256([]byte(appName + ":dashboard:" + token))
	return hex.EncodeToString(sum[:])
}

func (a *App) SetDashboardToken(token string) error {
	token = strings.TrimSpace(token)
	if token != "" && len([]rune(token)) < 12 {
		return errors.New("use at least 12 characters for the dashboard token")
	}
	err := a.mutateConfig(func(cfg *Config) error {
		if token == "" {
			cfg.Settings.DashboardTokenHash = ""
		} else {
			cfg.Settings.DashboardTokenHash = hashDashboardToken(token)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if token == "" {
		a.addActivity(deliveryLevelInfo, "Dashboard token removed.")
	} else {
		a.addActivity(deliveryLevelInfo, "Dashboard token enabled.")
	}
	return nil
}

func (a *App) DashboardTokenRequired() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Settings.DashboardTokenHash != ""
}

func (a *App) dashboardTokenValid(r *http.Request) bool {
	a.mu.RLock()
	expected := a.cfg.Settings.DashboardTokenHash
	a.mu.RUnlock()
	if expected == "" {
		return true
	}
	token := r.Header.Get("X-Dashboard-Token")
	if token == "" {
		return false
	}
	actual := hashDashboardToken(token)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

const (
	authFailureWindow = 15 * time.Minute
	authFailureLimit  = 10
)

type authFailureState struct {
	count int
	first time.Time
}

var dashboardAuthFailures = struct {
	sync.Mutex
	byClient map[string]authFailureState
}{byClient: map[string]authFailureState{}}

func authBlocked(client string, now time.Time) bool {
	dashboardAuthFailures.Lock()
	defer dashboardAuthFailures.Unlock()
	state, ok := dashboardAuthFailures.byClient[client]
	if !ok {
		return false
	}
	if now.Sub(state.first) > authFailureWindow {
		delete(dashboardAuthFailures.byClient, client)
		return false
	}
	return state.count >= authFailureLimit
}

func recordAuthFailure(client string, now time.Time) {
	dashboardAuthFailures.Lock()
	defer dashboardAuthFailures.Unlock()
	state := dashboardAuthFailures.byClient[client]
	if state.first.IsZero() || now.Sub(state.first) > authFailureWindow {
		state = authFailureState{first: now}
	}
	state.count++
	dashboardAuthFailures.byClient[client] = state
}

func resetDashboardAuthFailures() {
	dashboardAuthFailures.Lock()
	dashboardAuthFailures.byClient = map[string]authFailureState{}
	dashboardAuthFailures.Unlock()
}

func authClientKey(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}

func clearAuthFailures(client string) {
	dashboardAuthFailures.Lock()
	delete(dashboardAuthFailures.byClient, client)
	dashboardAuthFailures.Unlock()
}

// withDashboardAuth protects the local JSON API when a dashboard token is
// configured. Static assets, the dashboard shell, and /healthz stay reachable
// so the page can prompt for the token and Docker can keep health-checking.
// Repeated failures are throttled per client to slow online guessing.
func withDashboardAuth(app *App, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			now := time.Now()
			if authBlocked(authClientKey(r.RemoteAddr), now) {
				w.Header().Set("Retry-After", "900")
				writeAPIError(w, http.StatusTooManyRequests, errors.New("too many failed token attempts"))
				return
			}
			if !app.dashboardTokenValid(r) {
				recordAuthFailure(authClientKey(r.RemoteAddr), now)
				writeAPIError(w, http.StatusUnauthorized, errors.New("dashboard token required"))
				return
			}
			clearAuthFailures(authClientKey(r.RemoteAddr))
		}
		next.ServeHTTP(w, r)
	})
}
