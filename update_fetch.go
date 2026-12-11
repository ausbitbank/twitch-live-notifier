package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// inspectInstallTarget discovers how the running executable is installed.
func inspectInstallTarget() installTarget {
	executable, err := os.Executable()
	if err != nil {
		return installTarget{Mode: installModeUnsupported, Reason: "Could not determine the application path."}
	}
	if resolved, resolveErr := filepath.EvalSymlinks(executable); resolveErr == nil {
		executable = resolved
	}
	appImage := os.Getenv("APPIMAGE")
	if strings.TrimSpace(appImage) != "" {
		if resolved, resolveErr := filepath.EvalSymlinks(appImage); resolveErr == nil {
			appImage = resolved
		}
	}
	target := installTargetFor(executable, runtime.GOOS, runtime.GOARCH, appImage, runningInDocker())
	target.Executable = executable
	writablePath := target.Target
	if target.Mode == installModeAppBundle {
		writablePath = filepath.Dir(target.Target)
	}
	target.Writable = targetWritable(writablePath)
	if (target.Mode == installModeInPlace || target.Mode == installModeAppImage || target.Mode == installModeAppBundle) && !target.Writable {
		target.Mode = installModeGuided
		target.Reason = "The application folder is not writable. Move the app to a user-writable folder or update manually."
	}
	return target
}

func installTargetFor(executable, goos, goarch, appImage string, docker bool) installTarget {
	target := installTarget{Executable: executable}
	if docker {
		target.Mode = installModeGuided
		target.Reason = "Docker installations update with `docker compose pull` and `docker compose up -d`."
		return target
	}
	lower := strings.ToLower(strings.ReplaceAll(filepath.ToSlash(executable), "\\", "/"))
	switch goos {
	case "windows":
		target.Target = executable
		if strings.Contains(lower, "/program files") || strings.Contains(lower, "/windows/") {
			target.Mode = installModeGuided
			target.Reason = "This copy is installed system-wide. Download the installer to update it."
			return target
		}
		target.Mode = installModeInPlace
	case "linux":
		if strings.TrimSpace(appImage) != "" {
			target.Target = appImage
			target.Mode = installModeAppImage
			return target
		}
		if strings.HasSuffix(lower, ".appimage") {
			target.Target = executable
			target.Mode = installModeAppImage
			return target
		}
		target.Target = executable
		if strings.HasPrefix(lower, "/usr/") || strings.HasPrefix(lower, "/opt/") || strings.HasPrefix(lower, "/snap/") {
			target.Mode = installModeGuided
			target.Reason = "This copy is installed as a system package. Update it with your package manager or download the release manually."
			return target
		}
		target.Mode = installModeInPlace
	case "darwin":
		if index := strings.Index(executable, ".app/Contents/MacOS/"); index >= 0 {
			target.Target = executable[:index+len(".app")]
			target.Mode = installModeAppBundle
			return target
		}
		target.Target = executable
		target.Mode = installModeInPlace
	default:
		target.Mode = installModeUnsupported
		target.Reason = "Automatic updates are not supported on " + goos + "/" + goarch + "."
	}
	return target
}

func runningInDocker() bool {
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("TWITCH_LIVE_DOCKER"))); value != "" {
		return value == "1" || value == "true" || value == "yes"
	}
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("container"))); value == "docker" {
		return true
	}
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

func targetWritable(target string) bool {
	if strings.TrimSpace(target) == "" {
		return false
	}
	directory := target
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		directory = filepath.Dir(target)
	} else if err != nil {
		directory = filepath.Dir(target)
	}
	file, err := os.CreateTemp(directory, ".twitch-live-write-test-*")
	if err != nil {
		return false
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	return true
}

type preparedUpdate struct {
	Binary string
	Bundle string
}

// prepareUpdatePayload turns a downloaded file into the binary or bundle to
// install. Archive extraction stays inside workDir.
func prepareUpdatePayload(assetName, downloadPath, workDir string, target installTarget, goos, goarch string) (preparedUpdate, error) {
	name := strings.ToLower(assetName)
	if target.Mode == installModeAppBundle {
		if !isArchiveName(name) {
			return preparedUpdate{}, errors.New("the macOS release asset is not an app bundle archive")
		}
		extracted := filepath.Join(workDir, "extracted")
		if err := extractUpdateArchive(downloadPath, extracted, name); err != nil {
			return preparedUpdate{}, err
		}
		bundle, err := findAppBundle(extracted, goarch)
		if err != nil {
			return preparedUpdate{}, err
		}
		return preparedUpdate{
			Binary: filepath.Join(bundle, "Contents", "MacOS", "TwitchLiveNotifier"),
			Bundle: bundle,
		}, nil
	}
	if isArchiveName(name) {
		extracted := filepath.Join(workDir, "extracted")
		if err := extractUpdateArchive(downloadPath, extracted, name); err != nil {
			return preparedUpdate{}, err
		}
		binary, err := findExtractedBinary(extracted, goarch)
		if err != nil {
			return preparedUpdate{}, err
		}
		return preparedUpdate{Binary: binary}, nil
	}
	return preparedUpdate{Binary: downloadPath}, nil
}

func downloadFile(ctx context.Context, client *http.Client, rawURL, destination string, totalHint int64, onProgress func(bytes, total int64)) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", appName+"/"+Version)
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", response.StatusCode)
	}
	total := response.ContentLength
	if total <= 0 {
		total = totalHint
	}
	if onProgress != nil {
		onProgress(0, total)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	writer := &progressWriter{writer: file, total: total, onWrite: onProgress}
	_, copyErr := io.Copy(writer, response.Body)
	syncErr := file.Sync()
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(destination)
		return copyErr
	}
	if syncErr != nil {
		_ = os.Remove(destination)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(destination)
		return closeErr
	}
	if onProgress != nil {
		onProgress(writer.written, total)
	}
	return nil
}

func verifyFileSHA256(path, expected string) error {
	expected = strings.ToLower(strings.TrimSpace(expected))
	if expected == "" {
		return errors.New("the update has no SHA-256 checksum")
	}
	file, err := os.Open(path)
	if err != nil {
		return errors.New("could not read the downloaded update")
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return errors.New("could not read the downloaded update")
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != expected {
		return errors.New("the downloaded update failed its SHA-256 checksum")
	}
	return nil
}

// preflightBinary runs the new executable with --version. Windows GUI
// subsystem builds sometimes exit without output, so an empty but successful
// run is accepted.
func preflightBinary(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, "--version")
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	err := command.Run()
	if ctx.Err() != nil {
		return errors.New("the new version did not respond to --version")
	}
	if err != nil {
		if runtime.GOOS == "windows" && output.Len() == 0 {
			return nil
		}
		return fmt.Errorf("the new version failed its startup check: %v", err)
	}
	return nil
}
