package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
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
				writeAPIError(w, http.StatusBadRequest, err)
				return
			}
		}
		if request.DiscordID != nil {
			if err := app.SetChannelDiscordID(r.PathValue("id"), *request.DiscordID); err != nil {
				writeAPIError(w, http.StatusBadRequest, err)
				return
			}
		}
		if request.Filters != nil {
			if err := app.SetChannelFilters(r.PathValue("id"), *request.Filters); err != nil {
				writeAPIError(w, http.StatusBadRequest, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})
	mux.HandleFunc("DELETE /api/channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.RemoveChannel(r.PathValue("id")); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})
	mux.HandleFunc("POST /api/channels/bulk", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request importChannelsRequest
		if !decodeJSON(w, r, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		result, err := app.ImportChannelsRequest(ctx, request)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": result, "state": app.DashboardState()})
	})
	mux.HandleFunc("POST /api/twitch/imports", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		view, err := app.StartTwitchImport(ctx)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("GET /api/twitch/imports/{id}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		view, err := app.PollTwitchImport(ctx, r.PathValue("id"))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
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
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": result, "state": app.DashboardState()})
	})
	mux.HandleFunc("DELETE /api/twitch/imports/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		app.CancelTwitchImport(r.PathValue("id"))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/channels/{id}/check", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		started, err := app.StartChannelCheck(r.PathValue("id"))
		if err != nil {
			writeAPIError(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"started": started})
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
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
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
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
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
		count, err := app.SendSampleContext(ctx, r.PathValue("id"), request.WebhookIDs)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"message": fmt.Sprintf("Posted a sample to %d destination(s).", count),
		})
	})

}

func registerWebhookRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("POST /api/webhooks", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request webhookRequest
		if !decodeJSON(w, r, &request) {
			return
		}
		if _, err := app.AddWebhookInput(request.input(true)); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})
	mux.HandleFunc("PUT /api/webhooks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request webhookRequest
		if !decodeJSON(w, r, &request) {
			return
		}
		if _, err := app.UpdateWebhookInput(r.PathValue("id"), request.input(false)); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})
	mux.HandleFunc("DELETE /api/webhooks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.RemoveWebhook(r.PathValue("id")); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})
	mux.HandleFunc("POST /api/webhooks/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if _, err := app.TestWebhookContext(ctx, r.PathValue("id")); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"message": "Test message posted."})
	})

	mux.HandleFunc("POST /api/webhooks/test", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			URL       string `json:"url"`
			Username  string `json:"username"`
			AvatarURL string `json:"avatar_url"`
			ThreadID  string `json:"thread_id"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		result, err := app.TestWebhookDraftContext(ctx, request.URL, request.Username, request.AvatarURL, request.ThreadID)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"message":     "Test message posted.",
			"message_url": result.MessageURL(),
		})
	})

}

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
		started := app.RequestCheck()
		writeJSON(w, http.StatusOK, map[string]any{"started": started})
	})

	mux.HandleFunc("POST /api/pause", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if _, err := app.TogglePause(); err != nil {
			writeAPIError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})

	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			PollSeconds        int    `json:"poll_seconds"`
			StartAtLogin       bool   `json:"start_at_login"`
			Paused             bool   `json:"paused"`
			Theme              string `json:"theme"`
			DisableUpdateCheck bool   `json:"disable_update_check"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if err := app.UpdateSettings(Settings{
			PollSeconds:        request.PollSeconds,
			StartAtLogin:       request.StartAtLogin,
			Paused:             request.Paused,
			Theme:              Theme(request.Theme),
			DisableUpdateCheck: request.DisableUpdateCheck,
		}); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})

}

func registerConfigRoutes(mux *http.ServeMux, app *App, onQuit func()) {
	mux.HandleFunc("GET /api/updates", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, app.cachedUpdateStatus())
	})

	mux.HandleFunc("POST /api/updates/check", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, app.CheckForUpdates(ctx))
	})

	mux.HandleFunc("POST /api/config/export", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Secrets bool `json:"secrets"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		data, err := app.ExportConfigJSON(request.Secrets)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename="+configExportFilename(request.Secrets))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	})

	mux.HandleFunc("POST /api/config/import", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
		data, err := io.ReadAll(r.Body)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, errors.New("could not read the backup file"))
			return
		}
		if err := app.ImportConfig(data); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})

	mux.HandleFunc("PUT /api/dashboard-token", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		var request struct {
			Token string `json:"token"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if err := app.SetDashboardToken(request.Token); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})

	mux.HandleFunc("POST /api/open-data-folder", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.OpenDataFolder(); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		go func() {
			time.Sleep(250 * time.Millisecond)
			onQuit()
		}()
	})
}
