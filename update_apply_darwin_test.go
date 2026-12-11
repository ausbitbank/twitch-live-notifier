//go:build darwin

package main

import (
	"os"
	"testing"
)

func TestProcessRunningDarwin(t *testing.T) {
	if !processRunning(os.Getpid()) {
		t.Fatal("current process was not reported running")
	}
}
