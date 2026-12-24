// Package sleep is the context-aware sleep every adapter and runtime
// duplicated.
package sleep

import (
	"context"
	"time"
)

// Ctx blocks for d, or until ctx is done, whichever comes first. It reports
// true when the full duration elapsed and false when ctx ended it early; a
// caller that only wants the wait may ignore the result.
func Ctx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
