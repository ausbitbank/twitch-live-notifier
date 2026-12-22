package main

import (
	"context"
	"crypto/tls"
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
	scheme string
}

// startDashboard starts the local HTTP server. An empty listen address keeps
// the historical loopback default and port fallback. An explicit address (for
// example 0.0.0.0:8787 in Docker) is bound exactly and fails loudly if busy.
func startDashboard(app *App, onQuit func(), listen string) (*dashboardServer, error) {
	return startDashboardWithOptions(app, onQuit, listen, serverOptions{})
}

func startDashboardWithOptions(app *App, onQuit func(), listen string, options serverOptions) (*dashboardServer, error) {
	if err := validateTLSOptions(options); err != nil {
		return nil, err
	}
	setTrustedProxyOverrides(app, options.TrustedProxies)
	certPath := strings.TrimSpace(options.TLSCertPath)
	keyPath := strings.TrimSpace(options.TLSKeyPath)
	useTLS := options.TLSSelfSigned || (certPath != "" && keyPath != "")
	if options.TLSSelfSigned {
		generatedCert, generatedKey, err := ensureSelfSignedCert(app.DataDir())
		if err != nil {
			return nil, err
		}
		certPath, keyPath = generatedCert, generatedKey
	}
	if useTLS {
		if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
			return nil, fmt.Errorf("could not load the TLS certificate: %w", err)
		}
	}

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
				// A bare port means every interface, which triggers the automatic
				// dashboard token above when no token is configured.
				address = fmt.Sprintf(":%d", port)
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
		token := newDashboardToken()
		if err := app.SetDashboardToken(token); err != nil {
			return nil, fmt.Errorf("could not secure the non-loopback dashboard: %w", err)
		}
		fmt.Println("Dashboard token generated for this non-loopback listen address:", token)
		fmt.Println("Enter it when the dashboard prompts, or set a token in Settings.")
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
	scheme := "http"
	if useTLS {
		scheme = "https"
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	go func() {
		var serveErr error
		if useTLS {
			serveErr = server.ServeTLS(listener, certPath, keyPath)
		} else {
			serveErr = server.Serve(listener)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "Dashboard server stopped:", serveErr)
		}
	}()
	return &dashboardServer{app: app, server: server, port: port, host: host, scheme: scheme}, nil
}

func (s *dashboardServer) URL() string {
	scheme := s.scheme
	if scheme == "" {
		scheme = "http"
	}
	return fmt.Sprintf("%s://%s/", scheme, net.JoinHostPort(s.host, strconv.Itoa(s.port)))
}

func (s *dashboardServer) Shutdown(ctx context.Context) {
	if err := s.server.Shutdown(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "Dashboard shutdown:", err)
	}
}

// bootDashboard performs the shared constructor/start/listener sequence for
// the dashboard server and the Windows tray app.
func bootDashboard(configPath, listen string) (*App, *dashboardServer, chan struct{}, context.CancelFunc, error) {
	return bootDashboardWithOptions(configPath, listen, serverOptions{})
}

func bootDashboardWithOptions(configPath, listen string, options serverOptions) (*App, *dashboardServer, chan struct{}, context.CancelFunc, error) {
	app, err := NewApp(configPath)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := app.EnsureConfig(); err != nil {
		return nil, nil, nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	app.Start(ctx)
	quit := make(chan struct{}, 1)
	dashboard, err := startDashboardWithOptions(app, func() {
		select {
		case quit <- struct{}{}:
		default:
		}
	}, listen, options)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, err
	}
	return app, dashboard, quit, cancel, nil
}

// runDashboardServer owns both dashboard launch modes: a headless --serve
// process and a desktop launch that also opens the browser.
func runDashboardServer(configPath, listen string, openDashboard bool) int {
	return runDashboardServerWithOptions(configPath, listen, openDashboard, serverOptions{})
}

func runDashboardServerWithOptions(configPath, listen string, openDashboard bool, options serverOptions) int {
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

	app, dashboard, quit, cancel, err := bootDashboardWithOptions(configPath, listen, options)
	if err != nil {
		return cliError(err)
	}
	defer cancel()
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
	Label            string            `json:"label"`
	URL              string            `json:"url"`
	RoleIDs          []string          `json:"role_ids"`
	Enabled          *bool             `json:"enabled"`
	Template         Template          `json:"template"`
	Username         string            `json:"username"`
	AvatarURL        string            `json:"avatar_url"`
	ThreadID         string            `json:"thread_id"`
	Buttons          []TemplateButton  `json:"buttons"`
	UpdateSeconds    int               `json:"update_seconds"`
	Cleanup          CleanupSettings   `json:"cleanup"`
	ThreadName       string            `json:"thread_name"`
	MentionRules     *MentionRules     `json:"mention_rules"`
	TemplateVariants []TemplateVariant `json:"template_variants"`
	ViewerMilestones []int             `json:"viewer_milestones"`
	UpdateOnChange   bool              `json:"update_on_change"`
	ReminderMinutes  int               `json:"reminder_minutes"`
	ReminderTemplate *Template         `json:"reminder_template"`
}

func (r webhookRequest) input(defaultEnabled bool) WebhookInput {
	enabled := defaultEnabled
	if r.Enabled != nil {
		enabled = *r.Enabled
	}
	return WebhookInput{
		Label:            r.Label,
		URL:              r.URL,
		RoleIDs:          r.RoleIDs,
		Enabled:          enabled,
		Template:         r.Template,
		Username:         r.Username,
		AvatarURL:        r.AvatarURL,
		ThreadID:         r.ThreadID,
		Buttons:          r.Buttons,
		UpdateSeconds:    r.UpdateSeconds,
		Cleanup:          r.Cleanup,
		ThreadName:       r.ThreadName,
		MentionRules:     r.MentionRules,
		TemplateVariants: r.TemplateVariants,
		ViewerMilestones: r.ViewerMilestones,
		UpdateOnChange:   r.UpdateOnChange,
		ReminderMinutes:  r.ReminderMinutes,
		ReminderTemplate: r.ReminderTemplate,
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
		// Unmatched API routes answer 404 JSON; they must not fall through to
		// the dashboard HTML, or a typo or removed endpoint reads as success.
		if path := r.URL.Path; path == "/api" || strings.HasPrefix(path, "/api/") {
			writeAPIError(w, http.StatusNotFound, errors.New("unknown API route"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexHTML)
	})

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, app.StatePayload())
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		health := app.Health()
		code := http.StatusOK
		if health.Status != healthStatusHealthy {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, health)
	})
	registerChannelRoutes(mux, app)
	registerWebhookRoutes(mux, app)
	registerSettingsRoutes(mux, app)
	registerConfigRoutes(mux, app, onQuit)
	registerUndoRoutes(mux, app)
	registerBackupRoutes(mux, app)
	registerEventRoutes(mux, app)
	registerMetricsRoutes(mux, app)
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
		mutating := r.Method != http.MethodGet && r.Method != http.MethodHead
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
	return decodeJSONBody(w, r, target, false)
}

// decodeOptionalJSON accepts an empty body as the zero-value request.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	return decodeJSONBody(w, r, target, true)
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, target any, allowEmpty bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return true
		}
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

// writeMutationError maps shared App sentinels to consistent HTTP statuses.
func writeMutationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errChannelNotFound), errors.Is(err, errDestinationNotFound):
		writeAPIError(w, http.StatusNotFound, err)
	case errors.Is(err, errCheckInProgress), errors.Is(err, errRevisionConflict), errors.Is(err, errUndoUnavailable):
		writeAPIError(w, http.StatusConflict, err)
	case errors.Is(err, errStateSave):
		writeAPIError(w, http.StatusInternalServerError, err)
	default:
		writeAPIError(w, http.StatusBadRequest, err)
	}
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
