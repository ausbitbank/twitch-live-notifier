package main

import (
	"strings"
	"testing"
)

func TestParseSHA256SUMS(t *testing.T) {
	sums := parseSHA256SUMS([]byte(strings.Repeat("a", 64) + "  app-linux-amd64\n" + strings.Repeat("b", 64) + " *app.zip\ninvalid\n"))
	if sums["app-linux-amd64"] != strings.Repeat("a", 64) || sums["app.zip"] != strings.Repeat("b", 64) {
		t.Fatalf("sums = %+v", sums)
	}
}

func TestAssetSelectionAndVersionCompare(t *testing.T) {
	if !assetArchMatches("app-linux-amd64", "amd64") || assetArchMatches("app-linux-arm64", "amd64") {
		t.Fatal("amd64 architecture matching failed")
	}
	if !assetArchMatches("app-linux-arm64", "arm64") || assetArchMatches("app-linux-armv7", "amd64") {
		t.Fatal("arm architecture matching failed")
	}
	if compareVersions("v2.7.0", "2.6.1") <= 0 || compareVersions("2.6.1", "2.6.1") != 0 {
		t.Fatal("version comparison failed")
	}
	release := githubRelease{Assets: []githubAsset{
		{Name: "app-linux-amd64", BrowserDownloadURL: "https://example.test/amd64", Size: 10},
		{Name: "app-linux-arm64", BrowserDownloadURL: "https://example.test/arm64", Size: 20},
	}}
	asset, ok := selectReleaseAsset(release, "linux", "amd64", installModeInPlace)
	if !ok || asset.Name != "app-linux-amd64" || asset.Size != 10 {
		t.Fatalf("asset = %+v, %v", asset, ok)
	}
}
