package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.port")
	if err := writePortFile(path, 8787); err != nil {
		t.Fatalf("writePortFile: %v", err)
	}
	port, err := readPortFile(path)
	if err != nil || port != 8787 {
		t.Fatalf("readPortFile = %d, %v", port, err)
	}
	_ = os.Remove(path)
	if _, err := readPortFile(path); err == nil {
		t.Fatal("missing port file did not return an error")
	}
}
