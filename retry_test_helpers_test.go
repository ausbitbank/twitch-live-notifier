package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"twitch-live-notifier/internal/retry"
)

type retryRecorder struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (r *retryRecorder) sleep(_ context.Context, delay time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delays = append(r.delays, delay)
	return nil
}

func (r *retryRecorder) snapshot() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.delays...)
}

func stubRetrySleep(t *testing.T) *retryRecorder {
	t.Helper()
	recorder := &retryRecorder{}
	old := retry.Sleep
	retry.Sleep = recorder.sleep
	t.Cleanup(func() { retry.Sleep = old })
	return recorder
}
