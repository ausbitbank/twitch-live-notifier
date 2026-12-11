package main

import (
	"net/http/httptest"
	"testing"
)

func TestHistoryQueryHelpers(t *testing.T) {
	if historyLimit("bad") != defaultHistoryListLimit {
		t.Fatal("bad limit did not use the default")
	}
	if historyOffset("-1") != 0 {
		t.Fatal("negative offset was accepted")
	}
	request := httptest.NewRequest("GET", "/api/history?kind=posted&level=success&q=alpha", nil)
	filters := historyFilters(request)
	if filters.Kind != "posted" || filters.Level != "success" || filters.Query != "alpha" {
		t.Fatalf("filters = %+v", filters)
	}
}
