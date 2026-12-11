package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

func registerChannelRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("POST /api/channels", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Login string `json:"login"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		if _, err := app.AddChannelContext(ctx, request.Login); err != nil {
			writeMutationError(w, err)
			return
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
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if request.Enabled == nil && request.DiscordID == nil && request.Filters == nil {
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
			Template *Template `json:"template"`
			Clear    bool      `json:"clear"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		template := request.Template
		if request.Clear {
			template = nil
		}
		if err := app.SetRouteTemplate(r.PathValue("id"), r.PathValue("webhookID"), template); err != nil {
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
