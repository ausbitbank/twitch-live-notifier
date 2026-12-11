package main

import (
	"testing"
	"time"
)

func TestFormatUtilityHelpers(t *testing.T) {
	if got := firstNonEmpty("", "  ", "x"); got != "x" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
	if got := formatDuration(90 * time.Minute); got != "1h 30m" {
		t.Fatalf("formatDuration = %q", got)
	}
	if got := formatCount(1234567); got != "1,234,567" {
		t.Fatalf("formatCount = %q", got)
	}
}
