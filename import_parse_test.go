package main

import "testing"

func TestParseBulkLoginInput(t *testing.T) {
	entries := parseBulkLoginInput([]string{" alpha, beta\nGamma; alpha "})
	if len(entries) != 4 || entries[0] != "alpha" || entries[2] != "Gamma" {
		t.Fatalf("entries = %#v", entries)
	}
	if pluralSuffix(2) != "s" || pluralSuffix(1) != "" {
		t.Fatal("plural suffix changed")
	}
}
