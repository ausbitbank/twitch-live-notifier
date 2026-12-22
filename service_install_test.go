package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestServiceSystemdUserUnitGenerator(t *testing.T) {
	executable := "/opt/twitch live/twitch-live-notifier"
	configPath := "/home/alice/.config/twitch-live-notifier/config.json"
	unit := SystemdUserUnit(executable, configPath)
	expected := []string{
		"[Unit]",
		"Description=Twitch Live Notifier",
		"[Service]",
		`ExecStart="/opt/twitch live/twitch-live-notifier" --serve --config /home/alice/.config/twitch-live-notifier/config.json`,
		"Restart=on-failure",
		"RestartSec=5",
		"NoNewPrivileges=yes",
		"PrivateTmp=yes",
		"ProtectSystem=strict",
		"ProtectHome=read-only",
		`ReadWritePaths=/home/alice/.config/twitch-live-notifier`,
		"[Install]",
		"WantedBy=default.target",
	}
	for _, line := range expected {
		if !strings.Contains(unit, line) {
			t.Errorf("systemd unit missing %q\n%s", line, unit)
		}
	}
	plain := SystemdUserUnit("/usr/bin/tld", "/etc/tld/config.json")
	if !strings.Contains(plain, "ExecStart=/usr/bin/tld --serve --config /etc/tld/config.json") {
		t.Fatalf("simple paths were quoted unexpectedly:\n%s", plain)
	}
	spaced := SystemdUserUnit("/usr/bin/tld", "/home/alice/My Settings/config.json")
	if !strings.Contains(spaced, `ExecStart=/usr/bin/tld --serve --config "/home/alice/My Settings/config.json"`) ||
		!strings.Contains(spaced, `ReadWritePaths="/home/alice/My Settings"`) {
		t.Fatalf("paths containing spaces were not quoted:\n%s", spaced)
	}
}

func TestServiceLaunchAgentPlistGenerator(t *testing.T) {
	executable := "/Applications/Twitch & Notifier.app/Contents/MacOS/tld"
	configPath := "/Users/alice/Library/Application Support/tld/config.json"
	configDir := filepath.Dir(configPath)
	logDir := filepath.Join(configDir, "logs")
	plist := LaunchAgentPlist(executable, configPath, configDir, logDir)
	expected := []string{
		`<?xml version="1.0" encoding="UTF-8"?>`,
		"<key>Label</key>",
		"<string>com.twitchlivenotifier</string>",
		"<string>/Applications/Twitch &amp; Notifier.app/Contents/MacOS/tld</string>",
		"<string>--serve</string>",
		"<string>--config</string>",
		"<string>/Users/alice/Library/Application Support/tld/config.json</string>",
		"<key>RunAtLoad</key>",
		"<key>KeepAlive</key>",
		"<key>StandardOutPath</key>",
		"<string>" + filepath.Join(logDir, "service-out.log") + "</string>",
		"<key>StandardErrorPath</key>",
		"<string>" + filepath.Join(logDir, "service-error.log") + "</string>",
	}
	for _, line := range expected {
		if !strings.Contains(plist, line) {
			t.Errorf("launch agent plist missing %q\n%s", line, plist)
		}
	}
	if strings.Count(plist, "<true/>") != 2 {
		t.Fatalf("plist should contain RunAtLoad and KeepAlive true entries:\n%s", plist)
	}
}

func TestServiceWindowsScheduledTaskArgs(t *testing.T) {
	executable := `C:\Program Files\Twitch\tld.exe`
	configPath := `C:\Users\alice\config.json`
	args := WindowsScheduledTaskArgs(executable, configPath)
	want := []string{
		"/create",
		"/tn", "Twitch Live to Discord",
		"/sc", "onlogon",
		"/rl", "limited",
		"/tr", `"C:\Program Files\Twitch\tld.exe" --serve --config "C:\Users\alice\config.json"`,
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("WindowsScheduledTaskArgs = %#v, want %#v", args, want)
	}
	if got := WindowsScheduledTaskRun(executable, configPath); got != want[len(want)-1] {
		t.Fatalf("WindowsScheduledTaskRun = %q", got)
	}
}

type recordedServiceCommand struct {
	name string
	args []string
}

func recordingRunner(calls *[]recordedServiceCommand, failOn string, failErr error) serviceCommandRunner {
	return func(name string, args ...string) (string, error) {
		*calls = append(*calls, recordedServiceCommand{name: name, args: append([]string(nil), args...)})
		joined := name + " " + strings.Join(args, " ")
		if failOn != "" && strings.Contains(joined, failOn) {
			return "simulated failure", failErr
		}
		if len(args) > 0 && args[len(args)-1] == "is-active" || (len(args) >= 2 && args[1] == "is-active") {
			return "active\n", nil
		}
		if len(args) > 0 && args[0] == "print" {
			return "loaded", nil
		}
		return "ok", nil
	}
}

func TestServiceLinuxInstallUninstallAndStatus(t *testing.T) {
	home := t.TempDir()
	configPath := filepath.Join(home, "config.json")
	def := serviceDefinition{
		GOOS:       "linux",
		HomeDir:    home,
		ConfigPath: configPath,
		Executable: "/usr/local/bin/tld",
	}
	var calls []recordedServiceCommand
	runner := recordingRunner(&calls, "", nil)

	message, err := installServiceForOS("linux", def, runner)
	if err != nil {
		t.Fatalf("installServiceForOS: %v", err)
	}
	if !strings.Contains(message, "systemd user service") {
		t.Fatalf("install message = %q", message)
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "twitch-live-notifier.service")
	unit, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	if string(unit) != SystemdUserUnit(def.Executable, configPath) {
		t.Fatalf("installed unit differs from generator:\n%s", unit)
	}
	if len(calls) != 2 || calls[0].name != "systemctl" || !reflect.DeepEqual(calls[0].args, []string{"--user", "daemon-reload"}) ||
		!reflect.DeepEqual(calls[1].args, []string{"--user", "enable", "--now", "twitch-live-notifier.service"}) {
		t.Fatalf("install commands = %#v", calls)
	}

	calls = nil
	status, err := serviceStatusForOS("linux", def, runner)
	if err != nil {
		t.Fatalf("serviceStatusForOS: %v", err)
	}
	if !strings.Contains(status, "active") {
		t.Fatalf("status = %q", status)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"--user", "is-active", "twitch-live-notifier.service"}) {
		t.Fatalf("status commands = %#v", calls)
	}

	calls = nil
	message, err = uninstallServiceForOS("linux", def, runner)
	if err != nil {
		t.Fatalf("uninstallServiceForOS: %v", err)
	}
	if !strings.Contains(message, "Removed") {
		t.Fatalf("uninstall message = %q", message)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("unit file still exists: %v", err)
	}
	if len(calls) != 2 || !reflect.DeepEqual(calls[0].args, []string{"--user", "disable", "--now", "twitch-live-notifier.service"}) ||
		!reflect.DeepEqual(calls[1].args, []string{"--user", "daemon-reload"}) {
		t.Fatalf("uninstall commands = %#v", calls)
	}

	calls = nil
	message, err = uninstallServiceForOS("linux", def, runner)
	if err != nil {
		t.Fatalf("second uninstall: %v", err)
	}
	if !strings.Contains(message, "not installed") || len(calls) != 0 {
		t.Fatalf("second uninstall message=%q calls=%#v", message, calls)
	}
	message, err = serviceStatusForOS("linux", def, runner)
	if err != nil {
		t.Fatalf("status after uninstall: %v", err)
	}
	if !strings.Contains(message, "not installed") {
		t.Fatalf("status after uninstall = %q", message)
	}
}

func TestServiceLinuxCommandFailures(t *testing.T) {
	home := t.TempDir()
	def := serviceDefinition{
		GOOS:       "linux",
		HomeDir:    home,
		ConfigPath: filepath.Join(home, "config.json"),
		Executable: "/usr/local/bin/tld",
	}
	var calls []recordedServiceCommand
	runner := recordingRunner(&calls, "enable", errors.New("boom"))
	if _, err := installServiceForOS("linux", def, runner); err == nil || !strings.Contains(err.Error(), "enable the service") {
		t.Fatalf("install error = %v", err)
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "twitch-live-notifier.service")
	if _, err := os.Stat(unitPath); err != nil {
		t.Fatalf("unit file should remain after enable failure: %v", err)
	}

	calls = nil
	runner = recordingRunner(&calls, "is-active", errors.New("inactive"))
	if _, err := serviceStatusForOS("linux", def, runner); err == nil || !strings.Contains(err.Error(), "not active") {
		t.Fatalf("inactive status error = %v", err)
	}

	calls = nil
	runner = recordingRunner(&calls, "disable", errors.New("stop failed"))
	if _, err := uninstallServiceForOS("linux", def, runner); err == nil || !strings.Contains(err.Error(), "disable") {
		t.Fatalf("uninstall error = %v", err)
	}
	if _, err := os.Stat(unitPath); err != nil {
		t.Fatalf("unit file removed despite disable failure: %v", err)
	}
}

func TestServiceDarwinInstallUninstallAndStatus(t *testing.T) {
	home := t.TempDir()
	configPath := filepath.Join(home, "Library", "Application Support", "tld", "config.json")
	def := serviceDefinition{
		GOOS:       "darwin",
		HomeDir:    home,
		ConfigPath: configPath,
		Executable: "/Applications/Twitch Live Notifier.app/Contents/MacOS/tld",
		UID:        501,
	}
	var calls []recordedServiceCommand
	runner := recordingRunner(&calls, "bootstrap", errors.New("bootstrap failed"))

	message, err := installServiceForOS("darwin", def, runner)
	if err != nil {
		t.Fatalf("installServiceForOS: %v", err)
	}
	if !strings.Contains(message, "launch agent") {
		t.Fatalf("install message = %q", message)
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "com.twitchlivenotifier.plist")
	plist, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("read plist: %v", err)
	}
	if !strings.Contains(string(plist), "<string>com.twitchlivenotifier</string>") {
		t.Fatalf("plist content = %s", plist)
	}
	if _, err := os.Stat(def.logDir()); err != nil {
		t.Fatalf("log directory not created: %v", err)
	}
	if len(calls) != 2 || calls[0].name != "launchctl" || !reflect.DeepEqual(calls[0].args, []string{"bootstrap", "gui/501", plistPath}) {
		t.Fatalf("bootstrap commands = %#v", calls)
	}
	if !reflect.DeepEqual(calls[1].args, []string{"load", "-w", plistPath}) {
		t.Fatalf("fallback command = %#v", calls[1].args)
	}

	calls = nil
	status, err := serviceStatusForOS("darwin", def, runner)
	if err != nil {
		t.Fatalf("serviceStatusForOS: %v", err)
	}
	if !strings.Contains(status, "loaded") {
		t.Fatalf("status = %q", status)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"print", "gui/501/com.twitchlivenotifier"}) {
		t.Fatalf("status commands = %#v", calls)
	}

	calls = nil
	if _, err := uninstallServiceForOS("darwin", def, runner); err != nil {
		t.Fatalf("uninstallServiceForOS: %v", err)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("plist still exists: %v", err)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"bootout", "gui/501/com.twitchlivenotifier"}) {
		t.Fatalf("uninstall commands = %#v", calls)
	}

	message, err = uninstallServiceForOS("darwin", def, runner)
	if err != nil || !strings.Contains(message, "not installed") {
		t.Fatalf("second uninstall message=%q err=%v", message, err)
	}
}

func TestServiceWindowsAndUnsupportedOS(t *testing.T) {
	def := serviceDefinition{
		GOOS:       "windows",
		HomeDir:    t.TempDir(),
		ConfigPath: `C:\Users\alice\config.json`,
		Executable: `C:\Program Files\Twitch\tld.exe`,
	}
	var calls []recordedServiceCommand
	runner := recordingRunner(&calls, "", nil)
	if _, err := installServiceForOS("windows", def, runner); err != nil {
		t.Fatalf("windows install: %v", err)
	}
	if len(calls) != 1 || calls[0].name != "schtasks" || !reflect.DeepEqual(calls[0].args, WindowsScheduledTaskArgs(def.Executable, def.ConfigPath)) {
		t.Fatalf("windows install commands = %#v", calls)
	}

	calls = nil
	if _, err := serviceStatusForOS("windows", def, runner); err != nil {
		t.Fatalf("windows status: %v", err)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"/query", "/tn", "Twitch Live to Discord"}) {
		t.Fatalf("windows status commands = %#v", calls)
	}

	calls = nil
	if _, err := uninstallServiceForOS("windows", def, runner); err != nil {
		t.Fatalf("windows uninstall: %v", err)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"/delete", "/tn", "Twitch Live to Discord", "/f"}) {
		t.Fatalf("windows uninstall commands = %#v", calls)
	}

	calls = nil
	failing := recordingRunner(&calls, "/create", errors.New("access denied"))
	if _, err := installServiceForOS("windows", def, failing); err == nil || !strings.Contains(err.Error(), "scheduled task") {
		t.Fatalf("windows install error = %v", err)
	}

	if _, err := installServiceForOS("plan9", def, runner); err == nil {
		t.Fatal("unsupported install OS was accepted")
	}
	if _, err := uninstallServiceForOS("plan9", def, runner); err == nil {
		t.Fatal("unsupported uninstall OS was accepted")
	}
	if _, err := serviceStatusForOS("plan9", def, runner); err == nil {
		t.Fatal("unsupported status OS was accepted")
	}
}

func TestServiceInstallFilesystemErrors(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".config"), []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("prepare blocker: %v", err)
	}
	def := serviceDefinition{
		GOOS:       "linux",
		HomeDir:    home,
		ConfigPath: filepath.Join(home, "config.json"),
		Executable: "/usr/local/bin/tld",
	}
	var calls []recordedServiceCommand
	if _, err := installServiceForOS("linux", def, recordingRunner(&calls, "", nil)); err == nil {
		t.Fatal("installSystemdService accepted a blocked config directory")
	}

	darwinHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(darwinHome, "Library"), []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("prepare darwin blocker: %v", err)
	}
	darwinDef := def
	darwinDef.HomeDir = darwinHome
	if _, err := installServiceForOS("darwin", darwinDef, recordingRunner(&calls, "", nil)); err == nil {
		t.Fatal("installLaunchAgent accepted a blocked Library path")
	}
}
