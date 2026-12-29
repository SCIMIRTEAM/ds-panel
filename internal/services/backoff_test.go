package services

import (
	"testing"
	"time"
)

func TestBackoffScheduleAndJitter(t *testing.T) {
	noJitter := func(time.Duration) time.Duration { return 0 }
	want := []time.Duration{
		5 * time.Second,
		30 * time.Second,
		2 * time.Minute,
		10 * time.Minute,
		10 * time.Minute,
	}
	for i, w := range want {
		if got := BackoffDelay(i, 0, noJitter); got != w {
			t.Fatalf("attempt %d: got %v, want %v", i, got, w)
		}
	}
	// RetryAfter must be respected when larger than the backoff step.
	if got := BackoffDelay(0, 45*time.Second, noJitter); got != 45*time.Second {
		t.Fatalf("retryAfter ignored: got %v", got)
	}
	// Default crypto jitter must stay within +/-15%.
	for i, base := range backoffSteps {
		min := base - base*15/100
		max := base + base*15/100
		for range 32 {
			got := BackoffDelay(i, 0, nil)
			if got < min || got > max {
				t.Fatalf("attempt %d jitter out of bounds: got %v not in [%v,%v]", i, got, min, max)
			}
		}
	}
}
