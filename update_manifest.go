package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func manifestNeedsChecksums(manifest *updateManifest, goos, goarch, mode string) bool {
	if manifest == nil {
		return true
	}
	candidate, ok := manifestAssetForMode(manifest, goos, goarch, mode)
	return !ok || strings.TrimSpace(candidate.SHA256) == ""
}

// manifestAssetForMode picks a manifest entry only when its asset can actually
// be applied in this install mode. A manifest that points linux-amd64 at a raw
// binary does not prevent AppImage installs from falling back to the published
// AppImage asset.
func manifestAssetForMode(manifest *updateManifest, goos, goarch, mode string) (updateManifestAsset, bool) {
	if manifest == nil {
		return updateManifestAsset{}, false
	}
	for _, key := range manifestAssetKeys(goos, goarch, mode) {
		candidate, ok := manifest.Assets[key]
		if !ok || strings.TrimSpace(candidate.URL) == "" {
			continue
		}
		if !assetCompatible(mode, candidate.Name) {
			continue
		}
		return candidate, true
	}
	return updateManifestAsset{}, false
}

func fetchUpdateManifest(ctx context.Context, release githubRelease, asset githubAsset) (*updateManifest, error) {
	if strings.TrimSpace(asset.BrowserDownloadURL) == "" {
		return nil, errors.New("manifest has no download URL")
	}
	body, err := fetchUpdateAsset(ctx, updateHTTPClient, asset.BrowserDownloadURL, 2<<20)
	if err != nil {
		return nil, err
	}
	manifest, err := parseUpdateManifest(body)
	if err != nil {
		return nil, err
	}
	if updateSignatureRequired() {
		signatureAsset, ok := findReleaseAsset(release, updateManifestSignatureName)
		if !ok || strings.TrimSpace(signatureAsset.BrowserDownloadURL) == "" {
			return nil, errors.New("update-manifest.json is signed but no signature asset was published")
		}
		signature, err := fetchUpdateAsset(ctx, updateHTTPClient, signatureAsset.BrowserDownloadURL, 64<<10)
		if err != nil {
			return nil, err
		}
		if err := verifyUpdateManifestSignature(body, signature); err != nil {
			return nil, err
		}
	}
	return &manifest, nil
}

func fetchReleaseChecksums(ctx context.Context, release githubRelease) map[string]string {
	asset, ok := findReleaseAsset(release, updateChecksumsAssetName)
	if !ok {
		return nil
	}
	body, err := fetchUpdateAsset(ctx, updateHTTPClient, asset.BrowserDownloadURL, 2<<20)
	if err != nil {
		return nil
	}
	return parseSHA256SUMS(body)
}

func fetchUpdateAsset(ctx context.Context, client *http.Client, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", appName+"/"+Version)
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, limit))
}

func findReleaseAsset(release githubRelease, name string) (githubAsset, bool) {
	for _, asset := range release.Assets {
		if strings.EqualFold(strings.TrimSpace(asset.Name), strings.TrimSpace(name)) {
			return asset, true
		}
	}
	return githubAsset{}, false
}

func parseUpdateManifest(data []byte) (updateManifest, error) {
	var manifest updateManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return updateManifest{}, errors.New("update-manifest.json is not valid JSON")
	}
	if len(manifest.Assets) == 0 {
		return updateManifest{}, errors.New("update-manifest.json has no assets")
	}
	for key, asset := range manifest.Assets {
		if strings.TrimSpace(asset.URL) == "" {
			return updateManifest{}, fmt.Errorf("update-manifest.json asset %q has no URL", key)
		}
		if strings.TrimSpace(asset.SHA256) != "" {
			decoded, err := hex.DecodeString(strings.TrimSpace(asset.SHA256))
			if err != nil || len(decoded) != 32 {
				return updateManifest{}, fmt.Errorf("update-manifest.json asset %q has an invalid SHA-256", key)
			}
		}
	}
	return manifest, nil
}

func parseSHA256SUMS(data []byte) map[string]string {
	sums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		if len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		sums[name] = hash
		sums[filepathBase(name)] = hash
	}
	return sums
}

func filepathBase(path string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	if index := strings.LastIndex(path, "/"); index >= 0 {
		return path[index+1:]
	}
	return path
}

func findSHA256(sums map[string]string, name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	if sum := sums[name]; sum != "" {
		return sum
	}
	return sums[filepathBase(name)]
}

// manifestAssetKeys lists the manifest keys to try in preference order for a
// platform and install mode. Extra mode-specific keys are accepted so releases
// can publish both a raw binary and an AppImage.
func manifestAssetKeys(goos, goarch, mode string) []string {
	base := goos + "-" + goarch
	switch {
	case mode == installModeAppImage:
		return []string{base + "-appimage", base}
	case mode == installModeAppBundle:
		return []string{base, goos + "-universal"}
	default:
		return []string{base}
	}
}

// resolveUpdateAsset is the pure selection step shared by tests and the network
// path. It never fetches anything.
func resolveUpdateAsset(release githubRelease, manifest *updateManifest, goos, goarch, mode string, sums map[string]string) updateAsset {
	asset := updateAsset{}
	if candidate, ok := manifestAssetForMode(manifest, goos, goarch, mode); ok {
		asset = updateAsset{
			Name:   candidate.Name,
			URL:    candidate.URL,
			SHA256: strings.ToLower(strings.TrimSpace(candidate.SHA256)),
			Size:   candidate.Size,
		}
	}
	if asset.URL == "" {
		if candidate, ok := selectReleaseAsset(release, goos, goarch, mode); ok {
			asset = candidate
		}
	}
	if asset.SHA256 == "" {
		asset.SHA256 = findSHA256(sums, asset.Name)
	}
	return asset
}

func selectReleaseAsset(release githubRelease, goos, goarch, mode string) (updateAsset, bool) {
	preferences := assetPreferences(goos, goarch, mode)
	for _, preference := range preferences {
		for _, asset := range release.Assets {
			name := strings.TrimSpace(asset.Name)
			if name == "" || strings.TrimSpace(asset.BrowserDownloadURL) == "" {
				continue
			}
			if preference(name) {
				return updateAsset{Name: name, URL: asset.BrowserDownloadURL, Size: asset.Size}, true
			}
		}
	}
	return updateAsset{}, false
}

type assetPreference func(name string) bool

func assetPreferences(goos, goarch, mode string) []assetPreference {
	lower := func(name string) string { return strings.ToLower(name) }
	archOK := func(name string) bool { return assetArchMatches(name, goarch) }

	isRawExe := func(name string) bool {
		value := lower(name)
		return strings.HasSuffix(value, ".exe") && !strings.Contains(value, "setup") && !strings.Contains(value, "unins")
	}
	isWindowsZip := func(name string) bool {
		value := lower(name)
		return strings.Contains(value, "windows") && strings.HasSuffix(value, ".zip")
	}
	isSetup := func(name string) bool { return strings.Contains(lower(name), "setup") }
	isAppImage := func(name string) bool { return strings.HasSuffix(lower(name), ".appimage") }
	isLinuxArchive := func(name string) bool {
		value := lower(name)
		return strings.Contains(value, "linux") && (strings.HasSuffix(value, ".tar.gz") || strings.HasSuffix(value, ".tgz") || strings.HasSuffix(value, ".zip"))
	}
	isLinuxRaw := func(name string) bool {
		value := lower(name)
		if !strings.Contains(value, "linux") || strings.Contains(value, ".tar.gz") || strings.Contains(value, ".tgz") || strings.Contains(value, ".zip") || strings.Contains(value, ".deb") || strings.HasSuffix(value, ".appimage") {
			return false
		}
		return archOK(name)
	}
	isMacArchive := func(name string) bool {
		value := lower(name)
		return (strings.Contains(value, "macos") || strings.Contains(value, "darwin") || strings.Contains(value, "osx")) &&
			(strings.HasSuffix(value, ".tar.gz") || strings.HasSuffix(value, ".tgz") || strings.HasSuffix(value, ".zip"))
	}
	isMacRaw := func(name string) bool {
		value := lower(name)
		return (strings.Contains(value, "macos") || strings.Contains(value, "darwin")) && !strings.Contains(value, ".tar.gz") && !strings.Contains(value, ".zip") && archOK(name)
	}

	switch goos {
	case "windows":
		switch mode {
		case installModeInPlace, "":
			return []assetPreference{
				func(name string) bool { return lower(name) == "twitchlivenotifier.exe" },
				func(name string) bool { return isRawExe(name) && archOK(name) },
				isWindowsZip,
				isSetup,
			}
		}
		return []assetPreference{isSetup, isWindowsZip, isRawExe}
	case "linux":
		switch mode {
		case installModeAppImage:
			return []assetPreference{func(name string) bool { return isAppImage(name) && archOK(name) }}
		case installModeInPlace:
			return []assetPreference{isLinuxRaw, isLinuxArchive}
		default:
			return []assetPreference{
				func(name string) bool { return isAppImage(name) && archOK(name) },
				isLinuxRaw,
				isLinuxArchive,
				func(name string) bool { return strings.HasSuffix(lower(name), ".deb") && archOK(name) },
			}
		}
	case "darwin":
		return []assetPreference{isMacArchive, isMacRaw}
	default:
		if mode == installModeInPlace {
			return []assetPreference{isLinuxRaw, isLinuxArchive}
		}
		return []assetPreference{isLinuxArchive, isLinuxRaw}
	}
}

func assetArchMatches(name, goarch string) bool {
	value := strings.ToLower(name)
	hasARM := strings.Contains(value, "arm") || strings.Contains(value, "aarch64")
	has32BitX86 := strings.Contains(value, "386") || strings.Contains(value, "i686")
	switch strings.ToLower(goarch) {
	case "arm64":
		return hasARM
	case "amd64", "x86_64":
		return !hasARM && !has32BitX86
	default:
		return true
	}
}

// assetCompatible rejects installers that cannot be swapped in place.
func assetCompatible(mode, name string) bool {
	value := strings.ToLower(strings.TrimSpace(name))
	switch mode {
	case installModeAppImage:
		return strings.HasSuffix(value, ".appimage")
	case installModeAppBundle:
		return strings.HasSuffix(value, ".tar.gz") || strings.HasSuffix(value, ".tgz") || strings.HasSuffix(value, ".zip")
	case installModeInPlace:
		if strings.Contains(value, "setup") || strings.HasSuffix(value, ".deb") || strings.HasSuffix(value, ".msi") {
			return false
		}
		return value != ""
	default:
		return false
	}
}

// compareVersions compares dotted numeric versions, ignoring a leading v and
// any pre-release suffix. It returns -1, 0, or 1.
func compareVersions(left, right string) int {
	leftParts := versionParts(left)
	rightParts := versionParts(right)
	count := len(leftParts)
	if len(rightParts) > count {
		count = len(rightParts)
	}
	for i := 0; i < count; i++ {
		leftValue := 0
		if i < len(leftParts) {
			leftValue = leftParts[i]
		}
		rightValue := 0
		if i < len(rightParts) {
			rightValue = rightParts[i]
		}
		if leftValue < rightValue {
			return -1
		}
		if leftValue > rightValue {
			return 1
		}
	}
	return 0
}

func versionParts(value string) []int {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), "v"))
	if index := strings.IndexAny(value, "-+"); index >= 0 {
		value = value[:index]
	}
	rawParts := strings.Split(value, ".")
	parts := make([]int, 0, len(rawParts))
	for _, raw := range rawParts {
		number := 0
		for _, character := range raw {
			if character < '0' || character > '9' {
				break
			}
			number = number*10 + int(character-'0')
		}
		parts = append(parts, number)
	}
	return parts
}
