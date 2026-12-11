package main

import "testing"

func TestNormalizePollSecondsAndTheme(t *testing.T) {
	if got := normalizePollSeconds(0); got != 120 {
		t.Fatalf("zero poll = %d", got)
	}
	if got := normalizePollSeconds(1); got != 30 {
		t.Fatalf("low poll = %d", got)
	}
	if got := normalizePollSeconds(99999); got != 3600 {
		t.Fatalf("high poll = %d", got)
	}
	if normalizeTheme("neon") != themeDark || normalizeTheme(themeLight) != themeLight {
		t.Fatal("theme normalization failed")
	}
}
