package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChannelRouteDeleteMissing(t *testing.T) {
	app := newTestApp(t)
	mux := http.NewServeMux()
	registerChannelRoutes(mux, app)
	server := httptest.NewServer(withLocalJSONGuard(mux))
	defer server.Close()

	request, err := http.NewRequest(http.MethodDelete, server.URL+"/api/channels/missing", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", response.StatusCode)
	}
}
