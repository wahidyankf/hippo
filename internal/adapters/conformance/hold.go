package conformance

import (
	"context"
	"time"

	"github.com/wahidyankf/hippo/internal/adapters/system"
)

// Hold returns the deferral-probe hold over clock: it waits for the duration or until the caller cancels, whichever
// comes first. The composition root passes it to the conformance service, which never reads the clock itself.
func Hold(clock system.Clock) func(context.Context, time.Duration) {
	return func(ctx context.Context, duration time.Duration) {
		select {
		case <-ctx.Done():
		case <-clock.After(duration):
		}
	}
}
