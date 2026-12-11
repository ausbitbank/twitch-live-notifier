package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed web
var webFiles embed.FS

type dashboardServer struct {
	app    *App
	server *http.Server
	port   int
	host   string
}

// startDashboard starts the local HTTP server. An empty listen address keeps
// the historical loopback default and port fallback. An explicit address (for
// example 0.0.0.0:8787 in Docker) is bound exactly and fails loudly if busy.
func startDashboard(app *App, onQuit func(), listen string) (*dashboardServer, error) {
	handler := withSecurity(withDashboardAuth(app, withLocalJSONGuard(newDashboardHandler(app, onQuit))))
	var (
		listener net.Listener
		err      error
	)
	listen = strings.TrimSpace(listen)
	if listen == "" {
		for port := 8787; port <= 8799; port++ {
			listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err == nil {
				break
			}
		}
		if listener == nil {
			listener, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return nil, fmt.Errorf("could not start the local dashboard: %w", err)
			}
		}
	} else {
		address := listen
		if _, _, splitErr := net.SplitHostPort(address); splitErr != nil {
			if port, portErr := strconv.Atoi(strings.TrimPrefix(address, ":")); portErr == nil {
				address = fmt.Sprintf("127.0.0.1:%d", port)
			} else {
				return nil, fmt.Errorf("invalid --listen address %q: use host:port, for example 127.0.0.1:8787 or 0.0.0.0:8787", listen)
			}
		}
		listener, err = net.Listen("tcp", address)
		if err != nil {
			return nil, fmt.Errorf("could not listen on %s: %w", address, err)
		}
	}

	tcpAddress := listener.Addr().(*net.TCPAddr)
	if !tcpAddress.IP.IsLoopback() && !app.DashboardTokenRequired() {
		fmt.Fprintln(os.Stderr, "Warning: the dashboard is listening on a non-loopback address without a token. Anyone who can reach it can change settings; set a dashboard token or restrict --listen.")
	}
	port := tcpAddress.Port
	host := tcpAddress.IP.String()
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = server.Serve(listener)
	}()
	return &dashboardServer{app: app, server: server, port: port, host: host}, nil
}

func (s *dashboardServer) URL() string {
	return fmt.Sprintf("http://%s/", net.JoinHostPort(s.host, strconv.Itoa(s.port)))
}

func (s *dashboardServer) Shutdown(ctx context.Context) {
	_ = s.server.Shutdown(ctx)
}

// runDashboardServer owns both dashboard launch modes: a headless --serve
// process and a desktop launch that also opens the browser.
func runDashboardServer(configPath, listen string, openDashboard bool) int {
	prepareConsole()
	release, alreadyRunning, err := acquireInstanceLockWithRestartWait(instanceLockPath(configPath))
	if err != nil {
		return cliError(err)
	}
	defer release()
	if alreadyRunning {
		if url := waitForDashboard(configPath); url != "" {
			fmt.Println("Twitch Live to Discord is already running at", url)
			_ = openBrowser(url)
		} else {
			fmt.Println("Twitch Live to Discord is already running for this settings file.")
		}
		return 0
	}

	app, err := NewApp(configPath)
	if err != nil {
		return cliError(err)
	}
	if err := app.EnsureConfig(); err != nil {
		return cliError(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.Start(ctx)

	quit := make(chan struct{}, 1)
	dashboard, err := startDashboard(app, func() {
		select {
		case quit <- struct{}{}:
		default:
		}
	}, listen)
	if err != nil {
		return cliError(err)
	}
	portFile := serverPortPath(configPath)
	_ = writePortFile(portFile, dashboard.port)
	fmt.Printf("%s v%s\n", appName, Version)
	fmt.Println("Config:", configPath)
	fmt.Println("Dashboard:", dashboard.URL())
	fmt.Println("Health:", dashboard.URL()+"healthz")
	fmt.Println("Press Ctrl+C to stop.")
	if openDashboard {
		_ = openBrowser(dashboard.URL())
	}

	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	select {
	case <-signals.Done():
	case <-quit:
	}
	app.Shutdown()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	dashboard.Shutdown(shutdownCtx)
	_ = os.Remove(portFile)
	return 0
}

type webhookRequest struct {
	Label         string           `json:"label"`
	URL           string           `json:"url"`
	RoleIDs       []string         `json:"role_ids"`
	Enabled       bool             `json:"enabled"`
	Template      Template         `json:"template"`
	Username      string           `json:"username"`
	AvatarURL     string           `json:"avatar_url"`
	ThreadID      string           `json:"thread_id"`
	Buttons       []TemplateButton `json:"buttons"`
	UpdateSeconds int              `json:"update_seconds"`
	Cleanup       CleanupSettings  `json:"cleanup"`
}

func (r webhookRequest) input(defaultEnabled bool) WebhookInput {
	enabled := r.Enabled
	if defaultEnabled {
		enabled = true
	}
	return WebhookInput{
		Label:         r.Label,
		URL:           r.URL,
		RoleIDs:       r.RoleIDs,
		Enabled:       enabled,
		Template:      r.Template,
		Username:      r.Username,
		AvatarURL:     r.AvatarURL,
		ThreadID:      r.ThreadID,
		Buttons:       r.Buttons,
		UpdateSeconds: r.UpdateSeconds,
		Cleanup:       r.Cleanup,
	}
}

func newDashboardHandler(app *App, onQuit func()) http.Handler {
	mux := http.NewServeMux()
	registerHistoryRoutes(mux, app)
	registerImportRoutes(mux, app)
	registerBulkRoutes(mux, app)
	registerUpdateRoutes(mux, app)
	registerWebhookInspectRoutes(mux, app)
	staticFS, _ := fs.Sub(webFiles, "web")
	indexHTML, _ := fs.ReadFile(webFiles, "web/index.html")
	favicon, _ := fs.ReadFile(webFiles, "web/icon.png")
	followsHelper, _ := fs.ReadFile(webFiles, "web/follows-helper.html")

	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(favicon)
	})
	mux.HandleFunc("GET /follows-helper", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(followsHelper)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexHTML)
	})

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, app.DashboardState())
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		health := app.Health()
		code := http.StatusOK
		if health.Status != healthStatusHealthy {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, health)
	})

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
			Enabled   *bool    `json:"enabled"`
			DiscordID *string  `json:"discord_id"`
			Filters   *Filters `json:"filters"`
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
		var request struct {
			Logins []string `json:"logins"`
			Text   string   `json:"text"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		entries := append([]string(nil), request.Logins...)
		if strings.TrimSpace(request.Text) != "" {
			entries = append(entries, request.Text)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		result, err := app.ImportChannels(ctx, entries, nil)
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
			Theme:              request.Theme,
			DisableUpdateCheck: request.DisableUpdateCheck,
		}); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, app.DashboardState())
	})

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

	return mux
}

func withSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https: data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; font-src 'self';")
		next.ServeHTTP(w, r)
	})
}

// withLocalJSONGuard enforces the JSON/Origin contract for every mutating
// API route, so a newly added handler cannot forget requireLocalJSON.
func withLocalJSONGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutating := r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch
		if mutating && strings.HasPrefix(r.URL.Path, "/api/") {
			if !requireLocalJSON(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requireLocalJSON(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeAPIError(w, http.StatusUnsupportedMediaType, errors.New("expected application/json"))
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
			writeAPIError(w, http.StatusForbidden, errors.New("cross-origin request blocked"))
			return false
		}
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		writeAPIError(w, http.StatusBadRequest, errors.New("invalid JSON request"))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
}

func writeAPIError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func serverPortPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "server.port")
}

func waitForDashboard(configPath string) string {
	path := serverPortPath(configPath)
	for i := 0; i < 30; i++ {
		if port, err := readPortFile(path); err == nil {
			return fmt.Sprintf("http://127.0.0.1:%d/", port)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ""
}

func writePortFile(path string, port int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(port)), 0o600)
}

func readPortFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("invalid dashboard port")
	}
	return port, nil
}
