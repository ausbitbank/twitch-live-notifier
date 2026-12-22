package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const sseHeartbeatInterval = 20 * time.Second

type sseEvent struct {
	Revision uint64 `json:"revision"`
	Reason   string `json:"reason"`
}

type sseSubscriber struct {
	ch chan sseEvent
}

type sseHub struct {
	mu          sync.Mutex
	subscribers map[*sseSubscriber]struct{}
}

var appSSEHub sync.Map // map[*App]*sseHub

func sseHubFor(app *App) *sseHub {
	if value, ok := appSSEHub.Load(app); ok {
		return value.(*sseHub)
	}
	hub := &sseHub{subscribers: make(map[*sseSubscriber]struct{})}
	actual, _ := appSSEHub.LoadOrStore(app, hub)
	return actual.(*sseHub)
}

// Subscribe registers an SSE listener. The returned channel carries at most
// one pending event; bursts coalesce to the newest revision so a slow client
// cannot block mutations or grow memory. The returned function unsubscribes.
func (a *App) Subscribe() (<-chan sseEvent, func()) {
	hub := sseHubFor(a)
	subscriber := &sseSubscriber{ch: make(chan sseEvent, 1)}
	hub.mu.Lock()
	hub.subscribers[subscriber] = struct{}{}
	hub.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			hub.mu.Lock()
			if _, ok := hub.subscribers[subscriber]; ok {
				delete(hub.subscribers, subscriber)
				close(subscriber.ch)
			}
			hub.mu.Unlock()
		})
	}
	return subscriber.ch, unsubscribe
}

func broadcastSSE(app *App, revision uint64, reason string) {
	hub := sseHubFor(app)
	event := sseEvent{Revision: revision, Reason: reason}
	hub.mu.Lock()
	for subscriber := range hub.subscribers {
		select {
		case subscriber.ch <- event:
		default:
			// Replace the pending event with the newest one.
			select {
			case <-subscriber.ch:
			default:
			}
			select {
			case subscriber.ch <- event:
			default:
			}
		}
	}
	hub.mu.Unlock()
}

func (h *sseHub) subscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subscribers)
}

func writeSSEEvent(w http.ResponseWriter, event sseEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", payload)
	return err
}

func registerEventRoutes(mux *http.ServeMux, app *App) {
	if mux == nil {
		return
	}
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeAPIError(w, http.StatusInternalServerError, fmt.Errorf("streaming is not supported"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		events, unsubscribe := app.Subscribe()
		defer unsubscribe()
		if err := writeSSEEvent(w, sseEvent{Revision: app.currentRevision(), Reason: "hello"}); err != nil {
			return
		}
		flusher.Flush()

		ticker := time.NewTicker(sseHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case event, ok := <-events:
				if !ok {
					return
				}
				if err := writeSSEEvent(w, event); err != nil {
					return
				}
				flusher.Flush()
			case <-ticker.C:
				if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	})
}
