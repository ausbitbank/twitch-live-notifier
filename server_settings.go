package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
)

func registerSettingsRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("POST /api/preview", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Template     Template         `json:"template"`
			ChannelID    string           `json:"channel_id"`
			WebhookLabel string           `json:"webhook_label"`
			RoleIDs      []string         `json:"role_ids"`
			Username     string           `json:"username"`
			AvatarURL    string           `json:"avatar_url"`
			ThreadID     string           `json:"thread_id"`
			Buttons      []TemplateButton `json:"buttons"`
			Ended        bool             `json:"ended"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		payload, unknown := app.PreviewWebhook(Webhook{
			Label:     request.WebhookLabel,
			Template:  request.Template,
			RoleIDs:   request.RoleIDs,
			Username:  request.Username,
			AvatarURL: request.AvatarURL,
			ThreadID:  request.ThreadID,
			Buttons:   request.Buttons,
		}, request.ChannelID, request.Ended)
		writeJSON(w, http.StatusOK, map[string]any{
			"payload":              payload,
			"unknown_placeholders": unknown,
		})
	})

	mux.HandleFunc("POST /api/check", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.StartCheck(); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"started": true})
	})

	mux.HandleFunc("POST /api/pause", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if _, err := app.TogglePause(); err != nil {
			writeAPIError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})

	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			PollSeconds        *int            `json:"poll_seconds"`
			StartAtLogin       *bool           `json:"start_at_login"`
			Paused             *bool           `json:"paused"`
			Theme              *Theme          `json:"theme"`
			DisableUpdateCheck *bool           `json:"disable_update_check"`
			Language           *string         `json:"language"`
			CatchUpMissed      *string         `json:"catch_up_missed"`
			OpsAlerts          json.RawMessage `json:"ops_alerts"`
			TrustedProxies     *[]string       `json:"trusted_proxies"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		settings := app.ConfigSnapshot().Settings
		if request.PollSeconds != nil {
			settings.PollSeconds = *request.PollSeconds
		}
		if request.StartAtLogin != nil {
			settings.StartAtLogin = *request.StartAtLogin
		}
		if request.Paused != nil {
			settings.Paused = *request.Paused
		}
		if request.Theme != nil {
			settings.Theme = *request.Theme
		}
		if request.DisableUpdateCheck != nil {
			settings.DisableUpdateCheck = *request.DisableUpdateCheck
		}
		if request.Language != nil {
			settings.Language = *request.Language
		}
		if request.CatchUpMissed != nil {
			settings.CatchUpMissed = *request.CatchUpMissed
		}
		if len(request.OpsAlerts) > 0 {
			trimmed := bytes.TrimSpace(request.OpsAlerts)
			if bytes.Equal(trimmed, []byte("null")) {
				settings.OpsAlerts = nil
			} else {
				var ops OpsAlerts
				if err := json.Unmarshal(trimmed, &ops); err != nil {
					writeAPIError(w, http.StatusBadRequest, fmt.Errorf("invalid ops_alerts settings: %w", err))
					return
				}
				settings.OpsAlerts = &ops
			}
		}
		if request.TrustedProxies != nil {
			settings.TrustedProxies = *request.TrustedProxies
		}
		if err := app.UpdateSettings(settings); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})

}
