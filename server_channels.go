package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

func registerChannelRoutes(mux *http.ServeMux, app *App) {
	registerGroupRoutes(mux, app)
	mux.HandleFunc("POST /api/channels", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Login  string   `json:"login"`
			Groups []string `json:"groups"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		channel, err := app.AddChannelContext(ctx, request.Login)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		if request.Groups != nil {
			if err := app.SetChannelGroups(channel.ID, request.Groups); err != nil {
				writeMutationError(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("PUT /api/channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Enabled   *bool          `json:"enabled"`
			DiscordID *string        `json:"discord_id"`
			Filters   *StreamFilters `json:"filters"`
			Groups    *[]string      `json:"groups"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if request.Enabled == nil && request.DiscordID == nil && request.Filters == nil && request.Groups == nil {
			writeAPIError(w, http.StatusBadRequest, errors.New("no changes supplied"))
			return
		}
		if request.Enabled != nil {
			if err := app.SetChannelEnabled(r.PathValue("id"), *request.Enabled); err != nil {
				writeMutationError(w, err)
				return
			}
		}
		if request.DiscordID != nil {
			if err := app.SetChannelDiscordID(r.PathValue("id"), *request.DiscordID); err != nil {
				writeMutationError(w, err)
				return
			}
		}
		if request.Filters != nil {
			if err := app.SetChannelFilters(r.PathValue("id"), *request.Filters); err != nil {
				writeMutationError(w, err)
				return
			}
		}
		if request.Groups != nil {
			if err := app.SetChannelGroups(r.PathValue("id"), *request.Groups); err != nil {
				writeMutationError(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("DELETE /api/channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.RemoveChannel(r.PathValue("id")); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("POST /api/twitch/imports", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		view, err := app.StartTwitchImport(ctx)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("GET /api/twitch/imports/{id}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		view, err := app.PollTwitchImport(ctx, r.PathValue("id"))
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("POST /api/twitch/imports/{id}/import", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Logins []string `json:"logins"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		result, err := app.ImportTwitchFollows(r.PathValue("id"), request.Logins)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": result, "state": app.StateSnapshot()})
	})
	mux.HandleFunc("DELETE /api/twitch/imports/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if !app.CancelTwitchImport(r.PathValue("id")) {
			writeAPIError(w, http.StatusNotFound, errors.New("this import expired"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/channels/{id}/check", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.StartChannelCheck(r.PathValue("id")); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"started": true})
	})
	mux.HandleFunc("PUT /api/channels/{id}/destinations", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			WebhookIDs []string `json:"webhook_ids"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if err := app.SetDestinations(r.PathValue("id"), request.WebhookIDs); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("PUT /api/channels/{id}/destinations/{webhookID}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Template     json.RawMessage `json:"template"`
			Clear        bool            `json:"clear"`
			Reset        bool            `json:"reset"`
			Filters      json.RawMessage `json:"filters"`
			ClearFilters bool            `json:"clear_filters"`
			ThreadID     *string         `json:"thread_id"`
			ThreadName   *string         `json:"thread_name"`
			Username     *string         `json:"username"`
			AvatarURL    *string         `json:"avatar_url"`
			Buttons      json.RawMessage `json:"buttons"`
			Cleanup      json.RawMessage `json:"cleanup"`
			ClearCleanup bool            `json:"clear_cleanup"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		rawPresent := func(raw json.RawMessage) bool {
			return len(bytes.TrimSpace(raw)) > 0
		}
		rawNull := func(raw json.RawMessage) bool {
			return string(bytes.TrimSpace(raw)) == "null"
		}

		var input RouteOverridesInput
		input.Reset = request.Reset
		input.ClearTemplate = request.Clear
		input.ClearFilters = request.ClearFilters
		input.ClearCleanup = request.ClearCleanup
		input.ThreadID = request.ThreadID
		input.ThreadName = request.ThreadName
		input.Username = request.Username
		input.AvatarURL = request.AvatarURL

		if rawPresent(request.Template) {
			if rawNull(request.Template) {
				input.ClearTemplate = true
			} else {
				var template Template
				if err := json.Unmarshal(request.Template, &template); err != nil {
					writeMutationError(w, fmt.Errorf("invalid template: %w", err))
					return
				}
				input.HasTemplate = true
				input.Template = &template
			}
		}
		if rawPresent(request.Filters) {
			if rawNull(request.Filters) {
				input.ClearFilters = true
			} else {
				var filters StreamFilters
				if err := json.Unmarshal(request.Filters, &filters); err != nil {
					writeMutationError(w, fmt.Errorf("invalid filters: %w", err))
					return
				}
				input.Filters = &filters
			}
		}
		if rawPresent(request.Buttons) {
			if rawNull(request.Buttons) {
				empty := []TemplateButton(nil)
				input.Buttons = &empty
			} else {
				var buttons []TemplateButton
				if err := json.Unmarshal(request.Buttons, &buttons); err != nil {
					writeMutationError(w, fmt.Errorf("invalid buttons: %w", err))
					return
				}
				input.Buttons = &buttons
			}
		}
		if rawPresent(request.Cleanup) {
			if rawNull(request.Cleanup) {
				input.ClearCleanup = true
			} else {
				var cleanup CleanupSettings
				if err := json.Unmarshal(request.Cleanup, &cleanup); err != nil {
					writeMutationError(w, fmt.Errorf("invalid cleanup: %w", err))
					return
				}
				input.Cleanup = &cleanup
			}
		}

		if err := app.SetRouteOverrides(r.PathValue("id"), r.PathValue("webhookID"), input); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("POST /api/channels/{id}/sample", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			WebhookIDs []string `json:"webhook_ids"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		count, err := app.sendSampleContext(ctx, r.PathValue("id"), request.WebhookIDs)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"message": fmt.Sprintf("Posted a sample to %d destination(s).", count),
		})
	})

}
