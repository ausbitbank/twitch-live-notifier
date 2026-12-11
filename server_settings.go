package main

import (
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
			PollSeconds        *int   `json:"poll_seconds"`
			StartAtLogin       *bool  `json:"start_at_login"`
			Paused             *bool  `json:"paused"`
			Theme              *Theme `json:"theme"`
			DisableUpdateCheck *bool  `json:"disable_update_check"`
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
		if err := app.UpdateSettings(settings); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})

}
