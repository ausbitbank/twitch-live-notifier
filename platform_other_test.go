//go:build !windows

package main

import "testing"

func TestPlatformOtherHelpers(t *testing.T) {
	if platformName() == "" {
		t.Fatal("platform name is empty")
	}
	if startAtLoginSupported() {
		t.Fatal("non-Windows build should not support start at login")
	}
}
