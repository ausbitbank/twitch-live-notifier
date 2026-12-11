//go:build windows

package main

import "testing"

func TestPlatformWindowsHelpers(t *testing.T) {
	if platformName() != "windows" {
		t.Fatalf("platform name = %q", platformName())
	}
}
