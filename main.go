package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	configPath, pathErr := defaultConfigPath()
	if len(os.Args) == 1 {
		os.Exit(runDesktop(configPath, pathErr, true))
	}
	os.Exit(runCLI(os.Args[1:], configPath, pathErr))
}

func runCLI(args []string, configPath string, pathErr error) int {
	fs := flag.NewFlagSet("TwitchLiveNotifier", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		background         = fs.Bool("background", false, "start in the tray without opening the dashboard")
		check              = fs.Bool("check", false, "check all streamers once and exit")
		serve              = fs.Bool("serve", false, "run the dashboard without the tray icon")
		healthcheck        = fs.Bool("healthcheck", false, "check the local /healthz endpoint and exit")
		doctor             = fs.Bool("doctor", false, "print redacted diagnostics JSON and exit")
		installServiceFlag = fs.Bool("install-service", false, "install and start the native background service")
		uninstallFlag      = fs.Bool("uninstall-service", false, "stop and remove the native background service")
		serviceStatusFlag  = fs.Bool("service-status", false, "show the native background service status")
		healthcheckURLFlag = fs.String("healthcheck-url", "", "health endpoint URL used by --healthcheck")
		configFlag         = fs.String("config", "", "use a custom settings file")
		listenFlag         = fs.String("listen", "", "dashboard listen address (default 127.0.0.1:8787)")
		tlsCertFlag        = fs.String("tls-cert", "", "HTTPS certificate file")
		tlsKeyFlag         = fs.String("tls-key", "", "HTTPS private key file")
		tlsSelfSignedFlag  = fs.Bool("tls-self-signed", false, "serve HTTPS with a local self-signed certificate")
		trustedProxiesFlag = fs.String("trusted-proxies", "", "comma-separated proxy IPs or CIDRs trusted for X-Forwarded-For")
		showVersion        = fs.Bool("version", false, "print the version")
		showHelp           = fs.Bool("help", false, "show this help")
	)
	fs.BoolVar(showHelp, "h", false, "show this help")

	if err := fs.Parse(args); err != nil {
		prepareConsole()
		fmt.Fprintln(os.Stderr, "Invalid arguments.\n\n"+usageText())
		return 2
	}
	if fs.NArg() > 0 {
		prepareConsole()
		fmt.Fprintln(os.Stderr, "Unexpected argument: "+fs.Arg(0)+"\n\n"+usageText())
		return 2
	}
	if *showHelp {
		prepareConsole()
		fmt.Print(usageText())
		return 0
	}
	if *showVersion {
		prepareConsole()
		fmt.Printf("%s v%s\n", appName, Version)
		return 0
	}

	options := serverOptions{
		TLSCertPath:   strings.TrimSpace(*tlsCertFlag),
		TLSKeyPath:    strings.TrimSpace(*tlsKeyFlag),
		TLSSelfSigned: *tlsSelfSignedFlag,
	}
	if err := validateTLSOptions(options); err != nil {
		prepareConsole()
		fmt.Fprintln(os.Stderr, err.Error())
		return 2
	}
	if strings.TrimSpace(*trustedProxiesFlag) != "" {
		proxies, err := parseTrustedProxiesFlag(*trustedProxiesFlag)
		if err != nil {
			prepareConsole()
			fmt.Fprintln(os.Stderr, err.Error())
			return 2
		}
		options.TrustedProxies = proxies
	}

	actions := 0
	for _, enabled := range []bool{*background, *check, *serve, *healthcheck, *doctor, *installServiceFlag, *uninstallFlag, *serviceStatusFlag} {
		if enabled {
			actions++
		}
	}
	if actions > 1 {
		prepareConsole()
		fmt.Fprintln(os.Stderr, "Choose only one of --background, --check, --serve, --healthcheck, --doctor, --install-service, --uninstall-service, or --service-status.")
		return 2
	}
	if *healthcheck {
		rawURL := healthcheckURL(*healthcheckURLFlag, *listenFlag)
		explicitURL := strings.TrimSpace(*healthcheckURLFlag) != "" || strings.TrimSpace(os.Getenv("TWITCH_LIVE_HEALTH_URL")) != ""
		tlsEnabled := options.TLSSelfSigned || options.TLSCertPath != ""
		if tlsEnabled && !explicitURL && strings.HasPrefix(rawURL, "http://") {
			rawURL = "https://" + strings.TrimPrefix(rawURL, "http://")
		}
		return runHealthcheckWithOptions(rawURL, options.TLSSelfSigned)
	}

	if *configFlag != "" {
		configPath = *configFlag
		pathErr = nil
	}
	if pathErr != nil {
		return cliError(pathErr)
	}
	if strings.TrimSpace(configPath) == "" {
		return cliError(fmt.Errorf("could not determine the settings path"))
	}

	switch {
	case *background:
		return runDesktop(configPath, nil, false)
	case *serve:
		return runDashboardServerWithOptions(configPath, *listenFlag, false, options)
	case *check:
		return runCheckOnce(configPath)
	case *doctor:
		return runDoctor(configPath)
	case *installServiceFlag:
		return runServiceCLI(configPath, "install")
	case *uninstallFlag:
		return runServiceCLI(configPath, "uninstall")
	case *serviceStatusFlag:
		return runServiceCLI(configPath, "status")
	default:
		prepareConsole()
		fmt.Print(usageText())
		return 2
	}
}

func runServiceCLI(configPath, action string) int {
	var (
		message string
		err     error
	)
	switch action {
	case "install":
		message, err = installService(configPath)
	case "uninstall":
		message, err = uninstallService(configPath)
	default:
		message, err = serviceStatus(configPath)
	}
	prepareConsole()
	if err != nil {
		fmt.Fprintln(os.Stderr, "❌ "+err.Error())
		return 1
	}
	fmt.Println(message)
	return 0
}

func runDoctor(configPath string) int {
	app, err := NewApp(configPath)
	if err != nil {
		return cliError(err)
	}
	data, err := app.DiagnosticsJSON()
	if err != nil {
		return cliError(err)
	}
	prepareConsole()
	fmt.Print(string(data))
	return 0
}

func runCheckOnce(configPath string) int {
	release, alreadyRunning, err := acquireInstanceLock(instanceLockPath(configPath))
	if err != nil {
		return cliError(err)
	}
	defer release()
	if alreadyRunning {
		prepareConsole()
		fmt.Println("Another instance is already running; skipping this check to avoid duplicate posts.")
		return 0
	}

	app, err := NewApp(configPath)
	if err != nil {
		return cliError(err)
	}
	if err := app.EnsureConfig(); err != nil {
		return cliError(err)
	}
	summary, err := app.RunCheckNow(context.Background())
	if err != nil {
		return cliError(err)
	}
	prepareConsole()
	fmt.Printf("Checked %d streamer(s); posted %d alert(s).\n", summary.Channels, summary.Posted)
	if summary.Errors > 0 {
		fmt.Printf("%d check(s) failed.\n", summary.Errors)
		return 1
	}
	return 0
}

func cliError(err error) int {
	prepareConsole()
	fmt.Fprintln(os.Stderr, "❌ "+err.Error())
	return 1
}

func usageText() string {
	exe := filepath.Base(os.Args[0])
	if exe == "" || exe == "." {
		exe = "TwitchLiveNotifier"
	}
	settingsPath := "your user configuration folder"
	if path, err := defaultConfigPath(); err == nil {
		settingsPath = path
	}
	if platformName() == "windows" {
		return fmt.Sprintf(`%s v%s

Usage:
  %s
      Open the dashboard and keep monitoring in the system tray.

  %s --background
      Start in the tray without opening the browser. Used at login.

  %s --check
      Check every streamer once, post any pending alerts, and exit.

  %s --serve
      Run the dashboard without the tray icon.

  %s --healthcheck
      Probe the local /healthz endpoint and exit. Used by Docker.

  %s --doctor
      Print redacted diagnostics JSON and exit.

Options:
  --config PATH           Use a custom settings file.
  --listen ADDR           Dashboard address (default 127.0.0.1:8787).
  --tls-cert PATH         HTTPS certificate file (requires --tls-key).
  --tls-key PATH          HTTPS private key file (requires --tls-cert).
  --tls-self-signed       Serve HTTPS with a local self-signed certificate.
  --trusted-proxies LIST  Comma-separated proxy IPs or CIDRs for X-Forwarded-For.
  --install-service       Install and start the native background service.
  --uninstall-service     Stop and remove the native background service.
  --service-status        Show the native background service status.
  --healthcheck-url URL   Health URL for --healthcheck.
  --version               Print the version.
  --help, -h              Show this help.

Settings are stored in:
  %s
`, appName, Version, exe, exe, exe, exe, exe, exe, settingsPath)
	}
	return fmt.Sprintf(`%s v%s

Usage:
  %s
      Start the dashboard and open the browser.

  %s --serve
      Run the dashboard in the foreground without opening a browser.

  %s --check
      Check every streamer once, post any pending alerts, and exit.

  %s --healthcheck
      Probe the local /healthz endpoint and exit. Used by Docker.

  %s --doctor
      Print redacted diagnostics JSON and exit.

Options:
  --config PATH           Use a custom settings file.
  --listen ADDR           Dashboard address (default 127.0.0.1:8787).
  --tls-cert PATH         HTTPS certificate file (requires --tls-key).
  --tls-key PATH          HTTPS private key file (requires --tls-cert).
  --tls-self-signed       Serve HTTPS with a local self-signed certificate.
  --trusted-proxies LIST  Comma-separated proxy IPs or CIDRs for X-Forwarded-For.
  --install-service       Install and start the native background service.
  --uninstall-service     Stop and remove the native background service.
  --service-status        Show the native background service status.
  --healthcheck-url URL   Health URL for --healthcheck.
  --version               Print the version.
  --help, -h              Show this help.

Settings are stored in:
  %s
`, appName, Version, exe, exe, exe, exe, exe, settingsPath)
}
