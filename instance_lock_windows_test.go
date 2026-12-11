//go:build windows

package main

import (
	"path/filepath"
	"testing"
)

func TestWindowsInstanceLock(t *testing.T) {
	path := instanceLockPath(filepath.Join(t.TempDir(), "config.json"))
	release, _, err := acquireInstanceLock(path)
	if err != nil {
		t.Fatalf("acquireInstanceLock: %v", err)
	}
	if release != nil {
		release()
	}
}
