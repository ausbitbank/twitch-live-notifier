package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newScheduleTestServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("Client-ID") != twitchWebClientID {
			t.Errorf("missing Client-ID header")
		}
		var request struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if !strings.Contains(request.Query, "schedule") || !strings.Contains(request.Query, "segments") {
			t.Errorf("query missing schedule fields")
		}
		if request.Variables["login"] != "teststreamer" {
			t.Errorf("login variable = %q", request.Variables["login"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestFetchTwitchScheduleAt(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	body := `{"data":{"user":{"schedule":{"segments":[
		{"id":"past","title":"Past","startAt":"2026-12-22T11:00:00Z","categories":[{"name":"Old Game"}]},
		{"id":"cancelled","title":"Cancelled","startAt":"2026-12-22T12:15:00Z","cancelAt":"2026-12-22T12:10:00Z"},
		{"id":"flagged","title":"Flagged","startAt":"2026-12-22T12:20:00Z","isCancelled":true},
		{"id":"later","title":"Later","startAt":"2026-12-22T14:00:00Z","categories":[{"name":"Minecraft"}]},
		{"id":"next","title":"Next Stream","startAt":"2026-12-22T12:30:00Z","categories":[{"name":"Just Chatting"}]}
	]}}}}`
	server := newScheduleTestServer(t, body)
	setTwitchTestURL(t, server)

	segment, err := fetchTwitchScheduleAt(context.Background(), "TestStreamer", now)
	if err != nil {
		t.Fatalf("fetchTwitchScheduleAt returned error: %v", err)
	}
	if segment == nil {
		t.Fatal("segment is nil")
	}
	if segment.ID != "next" || segment.Title != "Next Stream" || segment.Game != "Just Chatting" {
		t.Fatalf("segment = %+v", segment)
	}
	wantStart := time.Date(2026, 12, 22, 12, 30, 0, 0, time.UTC)
	if !segment.StartAt.Equal(wantStart) {
		t.Fatalf("start = %v, want %v", segment.StartAt, wantStart)
	}
}

func TestFetchTwitchScheduleFallbackAndEmpty(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		body    string
		wantID  string
		wantErr bool
	}{
		{
			name:   "game fallback field",
			body:   `{"data":{"user":{"schedule":{"segments":[{"id":"one","title":"One","startAt":"2026-12-22T12:30:00Z","game":{"name":"Fallback Game"}}]}}}}`,
			wantID: "one",
		},
		{
			name: "no upcoming segment",
			body: `{"data":{"user":{"schedule":{"segments":[{"id":"old","title":"Old","startAt":"2026-12-22T10:00:00Z"}]}}}}`,
		},
		{
			name: "no schedule",
			body: `{"data":{"user":{"schedule":null}}}`,
		},
		{
			name:    "channel not found",
			body:    `{"data":{"user":null}}`,
			wantErr: true,
		},
		{
			name:    "graphql error",
			body:    `{"errors":[{"message":"service unavailable"}]}`,
			wantErr: true,
		},
		{
			name:    "invalid json",
			body:    `not-json`,
			wantErr: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newScheduleTestServer(t, test.body)
			setTwitchTestURL(t, server)
			segment, err := fetchTwitchScheduleAt(context.Background(), "teststreamer", now)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if test.wantID == "" {
				if segment != nil {
					t.Fatalf("segment = %+v, want nil", segment)
				}
				return
			}
			if segment == nil || segment.ID != test.wantID {
				t.Fatalf("segment = %+v, want ID %q", segment, test.wantID)
			}
			if test.wantID == "one" && segment.Game != "Fallback Game" {
				t.Fatalf("game = %q", segment.Game)
			}
		})
	}
}
