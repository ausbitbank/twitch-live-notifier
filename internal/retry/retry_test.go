package retry

import (
	"testing"
	"time"
)

func TestAfterFromHeaders(t *testing.T) {
	if got := AfterFromHeaders("1.5"); got != 1500*time.Millisecond {
		t.Fatalf("AfterFromHeaders = %v", got)
	}
	if got := AfterFromHeaders("bad"); got != 0 {
		t.Fatalf("bad header = %v", got)
	}
}

func TestBackoffIsBounded(t *testing.T) {
	for attempt := 0; attempt < 10; attempt++ {
		delay := Backoff(attempt, 100*time.Millisecond, time.Second)
		if delay <= 0 || delay > time.Second {
			t.Fatalf("attempt %d delay = %v", attempt, delay)
		}
	}
}
