package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigExportRoute(t *testing.T) {
	app := newTestApp(t)
	mux := http.NewServeMux()
	registerConfigRoutes(mux, app, func() {})
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()

	response, err := http.Post(server.URL+"/api/config/export", "application/json", strings.NewReader(`{"secrets":false}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("content disposition = %q", response.Header.Get("Content-Disposition"))
	}
}
