//go:build !windows

package main

import (
	"os"
	"testing"
)

func TestProcessRunning(t *testing.T) {
	if !processRunning(os.Getpid()) {
		t.Fatal("current process was not reported running")
	}
	if processRunning(0) {
		t.Fatal("pid 0 was reported running")
	}
}
