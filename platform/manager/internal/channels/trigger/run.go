package trigger

import "context"

// Queue runs the op queue's own loop: the watch-fed Pending/Settled/Stats
// mirror and one in-process consumer per registered channel type, on EVERY
// replica, never gated on leader election.
type Queue struct {
	// Run is the queue's loop; it returns when ctx ends.
	Run func(ctx context.Context) error
}

// Start runs the queue until ctx ends.
func (t *Queue) Start(ctx context.Context) error { return t.Run(ctx) }
