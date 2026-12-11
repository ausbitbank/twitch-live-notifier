//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestBatchQuote(t *testing.T) {
	if got := batchQuote("C:\\Program Files\\App.exe"); !strings.Contains(got, "Program Files") {
		t.Fatalf("batchQuote = %q", got)
	}
}
