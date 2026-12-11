package formatutil

import (
	"testing"
	"time"
)

func TestFormatUtilityHelpers(t *testing.T) {
	if got := FirstNonEmpty("", "  ", "x"); got != "x" {
		t.Fatalf("FirstNonEmpty = %q", got)
	}
	if got := Duration(90 * time.Minute); got != "1h 30m" {
		t.Fatalf("Duration = %q", got)
	}
	if got := Count(1234567); got != "1,234,567" {
		t.Fatalf("Count = %q", got)
	}
}
