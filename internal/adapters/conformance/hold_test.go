package conformance_test

import (
	"context"
	"testing"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/conformance"
	"github.com/wahidyankf/hippo/internal/adapters/system"
)

func TestHoldEndsWhenTheDurationElapses(t *testing.T) {
	t.Parallel()
	requested := time.Duration(0)
	fired := make(chan time.Time, 1)
	fired <- time.Time{}
	clock := system.Clock{After: func(duration time.Duration) <-chan time.Time {
		requested = duration

		return fired
	}}
	conformance.Hold(clock)(context.Background(), 2*time.Second)
	if requested != 2*time.Second {
		t.Fatalf("hold asked the clock for %v, want 2s", requested)
	}
}

func TestHoldEndsWhenTheCallerCancels(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clock := system.Clock{After: func(time.Duration) <-chan time.Time { return make(chan time.Time) }}
	conformance.Hold(clock)(ctx, time.Hour)
}
