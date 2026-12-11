package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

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
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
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
			writeMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, app.StateSnapshot())
	})

	mux.HandleFunc("POST /api/open-data-folder", func(w http.ResponseWriter, r *http.Request) {
		if !requireLocalJSON(w, r) {
			return
		}
		if err := app.OpenDataFolder(); err != nil {
			writeMutationError(w, err)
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
