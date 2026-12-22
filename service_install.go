package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	systemdServiceName = "twitch-live-notifier.service"
	launchAgentLabel   = "com.twitchlivenotifier"
	windowsTaskName    = "Twitch Live to Discord"
)

type serviceDefinition struct {
	GOOS       string
	HomeDir    string
	ConfigPath string
	Executable string
	UID        int
}

func (d serviceDefinition) configDir() string {
	return filepath.Dir(d.ConfigPath)
}

func (d serviceDefinition) logDir() string {
	return filepath.Join(d.configDir(), "logs")
}

type serviceCommandRunner func(name string, args ...string) (string, error)

var serviceRunner serviceCommandRunner = defaultServiceCommand

func defaultServiceCommand(name string, args ...string) (string, error) {
	output, err := exec.Command(name, args...).CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%s failed: %s", name, text)
		}
		return text, fmt.Errorf("%s failed: %w", name, err)
	}
	return text, nil
}

func systemdQuoteArgument(value string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(value)
	if !strings.ContainsAny(value, " \t\n\"'\\%") {
		return value
	}
	return `"` + escaped + `"`
}

// SystemdUserUnit renders a hardened systemd user unit for the given binary and
// settings path. It is a pure string generator so tests can inspect it.
func SystemdUserUnit(executable, configPath string) string {
	configDir := path.Dir(configPath)
	execStart := systemdQuoteArgument(executable) + " --serve --config " + systemdQuoteArgument(configPath)
	var builder strings.Builder
	builder.WriteString("[Unit]\n")
	builder.WriteString("Description=Twitch Live Notifier\n")
	builder.WriteString("After=network-online.target\n")
	builder.WriteString("Wants=network-online.target\n\n")
	builder.WriteString("[Service]\n")
	builder.WriteString("Type=simple\n")
	builder.WriteString("ExecStart=" + execStart + "\n")
	builder.WriteString("Restart=on-failure\n")
	builder.WriteString("RestartSec=5\n")
	builder.WriteString("NoNewPrivileges=yes\n")
	builder.WriteString("PrivateTmp=yes\n")
	builder.WriteString("ProtectSystem=strict\n")
	builder.WriteString("ProtectHome=read-only\n")
	builder.WriteString("ReadWritePaths=" + systemdQuoteArgument(configDir) + "\n\n")
	builder.WriteString("[Install]\n")
	builder.WriteString("WantedBy=default.target\n")
	return builder.String()
}

func xmlEscape(value string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	).Replace(value)
}

// LaunchAgentPlist renders a macOS LaunchAgent plist that keeps the service
// running and logs to the config folder.
func LaunchAgentPlist(executable, configPath, configDir, logDir string) string {
	var builder strings.Builder
	builder.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	builder.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	builder.WriteString(`<plist version="1.0">` + "\n")
	builder.WriteString("<dict>\n")
	builder.WriteString("  <key>Label</key>\n")
	builder.WriteString("  <string>" + xmlEscape(launchAgentLabel) + "</string>\n")
	builder.WriteString("  <key>ProgramArguments</key>\n")
	builder.WriteString("  <array>\n")
	builder.WriteString("    <string>" + xmlEscape(executable) + "</string>\n")
	builder.WriteString("    <string>--serve</string>\n")
	builder.WriteString("    <string>--config</string>\n")
	builder.WriteString("    <string>" + xmlEscape(configPath) + "</string>\n")
	builder.WriteString("  </array>\n")
	builder.WriteString("  <key>WorkingDirectory</key>\n")
	builder.WriteString("  <string>" + xmlEscape(configDir) + "</string>\n")
	builder.WriteString("  <key>RunAtLoad</key>\n")
	builder.WriteString("  <true/>\n")
	builder.WriteString("  <key>KeepAlive</key>\n")
	builder.WriteString("  <true/>\n")
	builder.WriteString("  <key>StandardOutPath</key>\n")
	builder.WriteString("  <string>" + xmlEscape(filepath.Join(logDir, "service-out.log")) + "</string>\n")
	builder.WriteString("  <key>StandardErrorPath</key>\n")
	builder.WriteString("  <string>" + xmlEscape(filepath.Join(logDir, "service-error.log")) + "</string>\n")
	builder.WriteString("</dict>\n")
	builder.WriteString("</plist>\n")
	return builder.String()
}

// WindowsScheduledTaskRun renders the /tr command string for schtasks.
func WindowsScheduledTaskRun(executable, configPath string) string {
	return `"` + executable + `" --serve --config "` + configPath + `"`
}

func WindowsScheduledTaskArgs(executable, configPath string) []string {
	return []string{
		"/create",
		"/tn", windowsTaskName,
		"/sc", "onlogon",
		"/rl", "limited",
		"/tr", WindowsScheduledTaskRun(executable, configPath),
	}
}

func systemdUnitPath(homeDir string) string {
	return filepath.Join(homeDir, ".config", "systemd", "user", systemdServiceName)
}

func launchAgentPath(homeDir string) string {
	return filepath.Join(homeDir, "Library", "LaunchAgents", launchAgentLabel+".plist")
}

func installServiceForOS(goos string, def serviceDefinition, runner serviceCommandRunner) (string, error) {
	switch goos {
	case "linux":
		return installSystemdService(def, runner)
	case "darwin":
		return installLaunchAgent(def, runner)
	case "windows":
		return installWindowsTask(def, runner)
	default:
		return "", fmt.Errorf("automatic service installation is not supported on %s", goos)
	}
}

func uninstallServiceForOS(goos string, def serviceDefinition, runner serviceCommandRunner) (string, error) {
	switch goos {
	case "linux":
		return uninstallSystemdService(def, runner)
	case "darwin":
		return uninstallLaunchAgent(def, runner)
	case "windows":
		return uninstallWindowsTask(def, runner)
	default:
		return "", fmt.Errorf("automatic service removal is not supported on %s", goos)
	}
}

func serviceStatusForOS(goos string, def serviceDefinition, runner serviceCommandRunner) (string, error) {
	switch goos {
	case "linux":
		return systemdServiceStatus(def, runner)
	case "darwin":
		return launchAgentStatus(def, runner)
	case "windows":
		return windowsTaskStatus(def, runner)
	default:
		return "", fmt.Errorf("service status is not supported on %s", goos)
	}
}

func installSystemdService(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	path := systemdUnitPath(def.HomeDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("could not create the systemd user folder: %w", err)
	}
	unit := SystemdUserUnit(def.Executable, def.ConfigPath)
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return "", fmt.Errorf("could not write the systemd user unit: %w", err)
	}
	if _, err := runner("systemctl", "--user", "daemon-reload"); err != nil {
		return "", fmt.Errorf("wrote %s but could not reload systemd: %w", path, err)
	}
	if _, err := runner("systemctl", "--user", "enable", "--now", systemdServiceName); err != nil {
		return "", fmt.Errorf("wrote %s but could not enable the service: %w", path, err)
	}
	return fmt.Sprintf("Installed and started the systemd user service at %s.", path), nil
}

func uninstallSystemdService(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	path := systemdUnitPath(def.HomeDir)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "The systemd user service is not installed.", nil
		}
		return "", fmt.Errorf("could not inspect the systemd user unit: %w", err)
	}
	if _, err := runner("systemctl", "--user", "disable", "--now", systemdServiceName); err != nil {
		return "", fmt.Errorf("could not disable the systemd user service: %w", err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("could not remove the systemd user unit: %w", err)
	}
	if _, err := runner("systemctl", "--user", "daemon-reload"); err != nil {
		return "", fmt.Errorf("removed %s but could not reload systemd: %w", path, err)
	}
	return "Removed the systemd user service.", nil
}

func systemdServiceStatus(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	path := systemdUnitPath(def.HomeDir)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "The systemd user service is not installed.", nil
		}
		return "", fmt.Errorf("could not inspect the systemd user unit: %w", err)
	}
	output, err := runner("systemctl", "--user", "is-active", systemdServiceName)
	if err != nil {
		state := strings.TrimSpace(output)
		if state == "" {
			state = err.Error()
		}
		return "", fmt.Errorf("the systemd user service is not active (%s)", state)
	}
	state := strings.TrimSpace(output)
	if state == "" {
		state = "active"
	}
	return fmt.Sprintf("The systemd user service is installed and %s.", state), nil
}

func installLaunchAgent(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	path := launchAgentPath(def.HomeDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("could not create the LaunchAgents folder: %w", err)
	}
	logDir := def.logDir()
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return "", fmt.Errorf("could not create the log folder: %w", err)
	}
	plist := LaunchAgentPlist(def.Executable, def.ConfigPath, def.configDir(), logDir)
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return "", fmt.Errorf("could not write the launch agent: %w", err)
	}
	domain := fmt.Sprintf("gui/%d", def.UID)
	if _, err := runner("launchctl", "bootstrap", domain, path); err != nil {
		if _, loadErr := runner("launchctl", "load", "-w", path); loadErr != nil {
			return "", fmt.Errorf("wrote %s but could not load the launch agent: %w", path, err)
		}
	}
	return fmt.Sprintf("Installed and started the launch agent at %s.", path), nil
}

func uninstallLaunchAgent(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	path := launchAgentPath(def.HomeDir)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "The launch agent is not installed.", nil
		}
		return "", fmt.Errorf("could not inspect the launch agent: %w", err)
	}
	domain := fmt.Sprintf("gui/%d", def.UID)
	if _, err := runner("launchctl", "bootout", domain+"/"+launchAgentLabel); err != nil {
		_, _ = runner("launchctl", "unload", "-w", path)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("could not remove the launch agent: %w", err)
	}
	return "Removed the launch agent.", nil
}

func launchAgentStatus(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	path := launchAgentPath(def.HomeDir)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "The launch agent is not installed.", nil
		}
		return "", fmt.Errorf("could not inspect the launch agent: %w", err)
	}
	domain := fmt.Sprintf("gui/%d/%s", def.UID, launchAgentLabel)
	if _, err := runner("launchctl", "print", domain); err != nil {
		return "", fmt.Errorf("the launch agent is installed but not loaded: %w", err)
	}
	return "The launch agent is installed and loaded.", nil
}

func installWindowsTask(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	args := WindowsScheduledTaskArgs(def.Executable, def.ConfigPath)
	if _, err := runner("schtasks", args...); err != nil {
		return "", fmt.Errorf("could not create the scheduled task: %w", err)
	}
	return fmt.Sprintf("Installed the scheduled task %q.", windowsTaskName), nil
}

func uninstallWindowsTask(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	if _, err := runner("schtasks", "/delete", "/tn", windowsTaskName, "/f"); err != nil {
		return "", fmt.Errorf("could not delete the scheduled task: %w", err)
	}
	return fmt.Sprintf("Removed the scheduled task %q.", windowsTaskName), nil
}

func windowsTaskStatus(def serviceDefinition, runner serviceCommandRunner) (string, error) {
	if _, err := runner("schtasks", "/query", "/tn", windowsTaskName); err != nil {
		return "", fmt.Errorf("the scheduled task is not installed or could not be queried: %w", err)
	}
	return fmt.Sprintf("The scheduled task %q is installed.", windowsTaskName), nil
}

func currentServiceDefinition(configPath string) (serviceDefinition, error) {
	absoluteConfig, err := filepath.Abs(configPath)
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("could not resolve the settings path: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("could not locate the executable: %w", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("could not resolve the executable path: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("could not determine the home folder: %w", err)
	}
	uid := 0
	if current, err := user.Current(); err == nil {
		if parsed, err := strconv.Atoi(current.Uid); err == nil {
			uid = parsed
		}
	}
	return serviceDefinition{
		GOOS:       runtime.GOOS,
		HomeDir:    home,
		ConfigPath: absoluteConfig,
		Executable: executable,
		UID:        uid,
	}, nil
}

func installService(configPath string) (string, error) {
	def, err := currentServiceDefinition(configPath)
	if err != nil {
		return "", err
	}
	return installServiceForOS(def.GOOS, def, serviceRunner)
}

func uninstallService(configPath string) (string, error) {
	def, err := currentServiceDefinition(configPath)
	if err != nil {
		return "", err
	}
	return uninstallServiceForOS(def.GOOS, def, serviceRunner)
}

func serviceStatus(configPath string) (string, error) {
	def, err := currentServiceDefinition(configPath)
	if err != nil {
		return "", err
	}
	return serviceStatusForOS(def.GOOS, def, serviceRunner)
}
