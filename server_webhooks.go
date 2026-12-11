package main

import (
	"context"
	"net/http"
	"time"
)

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
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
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
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("DELETE /api/webhooks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.RemoveWebhook(r.PathValue("id")); err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})
	mux.HandleFunc("POST /api/webhooks/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if _, err := app.testWebhookContext(ctx, r.PathValue("id")); err != nil {
			writeMutationError(w, err)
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
		result, err := app.testWebhookDraftContext(ctx, request.URL, request.Username, request.AvatarURL, request.ThreadID)
		if err != nil {
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"message":     "Test message posted.",
			"message_url": result.MessageURL(),
		})
	})

}
