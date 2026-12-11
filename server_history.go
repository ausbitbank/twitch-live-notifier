package main

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// registerHistoryRoutes wires the delivery-history and diagnostics endpoints.
// The integration lane calls this from newDashboardHandler.
func registerHistoryRoutes(mux *http.ServeMux, app *App) {
	if mux == nil {
		return
	}

	mux.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		limit := historyLimit(r.URL.Query().Get("limit"))
		offset := historyOffset(r.URL.Query().Get("offset"))
		filters := historyFilters(r)
		entries, total := app.deliveryHistoryLog().ListOffset(limit, offset, filters)
		if entries == nil {
			entries = []DeliveryRecord{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"entries": entries,
			"total":   total,
			"limit":   limit,
			"offset":  offset,
		})
	})

	mux.HandleFunc("GET /api/history/export", func(w http.ResponseWriter, r *http.Request) {
		if format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))); format != "" && format != "csv" {
			writeAPIError(w, http.StatusBadRequest, errors.New("the history export format must be csv"))
			return
		}
		entries, _ := app.deliveryHistoryLog().List(maxHistoryListLimit, historyFilters(r))
		data, err := HistoryCSV(entries)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, errors.New("could not build the history export"))
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"twitch-live-history-"+time.Now().Format("20060102-150405")+".csv\"")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	})

	mux.HandleFunc("DELETE /api/history", func(w http.ResponseWriter, r *http.Request) {
		// Clearing history has no request body, so do not insist on a JSON
		// Content-Type. Still block a cross-origin browser request.
		if !historyOriginAllowed(w, r) {
			return
		}
		if err := app.deliveryHistoryLog().Clear(); err != nil {
			writeAPIError(w, http.StatusInternalServerError, errors.New("could not clear the delivery history"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /api/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, buildDiagnostics(app, app.deliveryHistoryLog()))
	})
}

// historyFilters reads the shared filter parameters used by the list and
// export endpoints.
func historyFilters(r *http.Request) DeliveryFilters {
	return DeliveryFilters{
		Kind:      r.URL.Query().Get("kind"),
		Level:     r.URL.Query().Get("level"),
		ChannelID: r.URL.Query().Get("channel_id"),
		WebhookID: r.URL.Query().Get("webhook_id"),
		Query:     firstNonEmpty(r.URL.Query().Get("q"), r.URL.Query().Get("query"), r.URL.Query().Get("search")),
	}
}

// historyOffset parses the offset query parameter for incremental history
// loading. Negative or invalid offsets start from the newest record.
func historyOffset(raw string) int {
	offset, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || offset < 0 {
		return 0
	}
	if offset > maxHistoryListLimit {
		return maxHistoryListLimit
	}
	return offset
}

// historyLimit parses the limit query parameter, falling back to the dashboard
// default and clamping to the persisted cap.
func historyLimit(raw string) int {
	limit := defaultHistoryListLimit
	if value, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		limit = value
	}
	if limit <= 0 {
		limit = defaultHistoryListLimit
	}
	if limit > maxHistoryListLimit {
		limit = maxHistoryListLimit
	}
	return limit
}

// historyOriginAllowed mirrors the same-origin check used by requireLocalJSON
// without requiring a JSON body.
func historyOriginAllowed(w http.ResponseWriter, r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
		writeAPIError(w, http.StatusForbidden, errors.New("cross-origin request blocked"))
		return false
	}
	return true
}
