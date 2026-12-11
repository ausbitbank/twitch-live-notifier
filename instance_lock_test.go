package main

import (
	"path/filepath"
	"testing"
)

func TestInstanceLockPath(t *testing.T) {
	dir := t.TempDir()
	path := instanceLockPath(filepath.Join(dir, "config.json"))
	if path != filepath.Join(dir, "instance.lock") {
		t.Fatalf("lock path = %q", path)
	}
}
