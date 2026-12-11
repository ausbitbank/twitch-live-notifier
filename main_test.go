package main

import (
	"path/filepath"
	"testing"
)

func TestRunCLIRejectsConflictingActions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if code := runCLI([]string{"--check", "--serve"}, path, nil); code != 2 {
		t.Fatalf("conflicting actions exit code = %d, want 2", code)
	}
}

func TestRunCLIRejectsUnknownFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if code := runCLI([]string{"--not-a-flag"}, path, nil); code != 2 {
		t.Fatalf("unknown flag exit code = %d, want 2", code)
	}
}

func TestRunCLIRejectsStrayArgument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if code := runCLI([]string{"extra"}, path, nil); code != 2 {
		t.Fatalf("stray argument exit code = %d, want 2", code)
	}
}

func TestRunCLIEarlyExitsSucceed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, args := range [][]string{{"--version"}, {"--help"}, {"-h"}} {
		if code := runCLI(args, path, nil); code != 0 {
			t.Fatalf("%v exit code = %d, want 0", args, code)
		}
	}
}
