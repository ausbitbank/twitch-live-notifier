package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type testStreamWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	body    bytes.Buffer
	flushed chan struct{}
}

func newTestStreamWriter() *testStreamWriter {
	return &testStreamWriter{
		header:  make(http.Header),
		flushed: make(chan struct{}, 1),
	}
}

func (w *testStreamWriter) Header() http.Header {
	return w.header
}

func (w *testStreamWriter) WriteHeader(status int) {
	w.mu.Lock()
	w.status = status
	w.mu.Unlock()
}

func (w *testStreamWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(data)
}

func (w *testStreamWriter) Flush() {
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}

func (w *testStreamWriter) bodyString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

func readSSEEvent(t *testing.T, reader *bufio.Reader) sseEvent {
	t.Helper()
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE line: %v", err)
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event sseEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatalf("decode SSE event %q: %v", line, err)
		}
		return event
	}
}

func TestSSEHubCoalescesAndUnsubscribes(t *testing.T) {
	app := newTestApp(t)
	events, unsubscribe := app.Subscribe()
	defer unsubscribe()

	broadcastSSE(app, 1, "first")
	broadcastSSE(app, 2, "second")
	select {
	case event := <-events:
		if event.Revision != 2 || event.Reason != "second" {
			t.Fatalf("coalesced event = %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for coalesced event")
	}

	broadcastSSE(app, 3, "third")
	select {
	case event := <-events:
		if event.Revision != 3 || event.Reason != "third" {
			t.Fatalf("event = %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}

	unsubscribe()
	unsubscribe()
	if count := sseHubFor(app).subscriberCount(); count != 0 {
		t.Fatalf("subscriber count after unsubscribe = %d", count)
	}
	if _, ok := <-events; ok {
		t.Fatal("unsubscribed event channel remained open")
	}
}

func TestSSEHandlerCleansUpOnContextCancel(t *testing.T) {
	app := newTestApp(t)
	handler := newDashboardHandler(app, func() {})
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	writer := newTestStreamWriter()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(writer, request)
		close(done)
	}()

	select {
	case <-writer.flushed:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial SSE flush")
	}
	if count := sseHubFor(app).subscriberCount(); count != 1 {
		t.Fatalf("subscriber count = %d, want 1", count)
	}
	body := writer.bodyString()
	if !strings.Contains(body, `"reason":"hello"`) || !strings.HasPrefix(writer.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("initial stream body=%q content-type=%q", body, writer.Header().Get("Content-Type"))
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSE handler did not stop after context cancellation")
	}
	if count := sseHubFor(app).subscriberCount(); count != 0 {
		t.Fatalf("subscriber count after cancel = %d, want 0", count)
	}
}

func TestSSEStreamingRequiresAuthAndBroadcasts(t *testing.T) {
	app := newTestApp(t)
	const token = "test-dashboard-token-123"
	if err := app.SetDashboardToken(token); err != nil {
		t.Fatalf("SetDashboardToken: %v", err)
	}
	handler := withDashboardAuth(app, newDashboardHandler(app, func() {}))
	server := httptest.NewServer(handler)
	defer server.Close()

	unauthorized, err := http.Get(server.URL + "/api/events")
	if err != nil {
		t.Fatalf("unauthorized GET: %v", err)
	}
	unauthorized.Body.Close()
	if unauthorized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d, want 401", unauthorized.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.Header.Set("X-Dashboard-Token", token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", response.StatusCode)
	}
	reader := bufio.NewReader(response.Body)
	hello := readSSEEvent(t, reader)
	if hello.Reason != "hello" || hello.Revision != app.currentRevision() {
		t.Fatalf("hello event = %+v (revision %d)", hello, app.currentRevision())
	}

	before := app.currentRevision()
	if err := app.mutateStateLabeled("Changed settings.", "settings-changed", func(cfg *Config, statuses map[string]ChannelStatus) (bool, error) {
		cfg.Settings.PollSeconds = 240
		return true, nil
	}); err != nil {
		t.Fatalf("mutateStateLabeled: %v", err)
	}
	update := readSSEEvent(t, reader)
	if update.Revision != before+1 || update.Reason != "settings-changed" {
		t.Fatalf("update event = %+v, want revision %d reason settings-changed", update, before+1)
	}
}
