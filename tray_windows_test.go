//go:build windows

package main

import "testing"

func TestWindowsTrayBuild(t *testing.T) {
	if appName == "" {
		t.Fatal("app name is empty")
	}
}
