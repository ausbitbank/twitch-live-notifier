package main

import (
	"path/filepath"
	"testing"
)

func TestSafeArchivePathAndArchiveName(t *testing.T) {
	dir := t.TempDir()
	path, err := safeArchivePath(dir, "bin/app")
	if err != nil {
		t.Fatalf("safe path: %v", err)
	}
	if filepath.Dir(path) == "" {
		t.Fatal("safe path is empty")
	}
	if _, err := safeArchivePath(dir, "../escape"); err == nil {
		t.Fatal("path traversal was accepted")
	}
	if !isArchiveName("update.zip") || isArchiveName("update.exe") {
		t.Fatal("archive name detection changed")
	}
}
