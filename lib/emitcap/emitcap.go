// Package emitcap is the per-source emit cap signal adapters share: a local
// backstop that turns a fast runaway from "etcd fills up" into "a condition
// says something is wrong".
//
// It counts, it does not carry signals — the caller slices its own batch by
// the number Allow returns, which keeps the package free of any signal type.
//
// Clipping is never silent: Allow reports how many were clipped so the caller
// can say so. A dropped signal nobody is told about is how an incident goes
// missing.
package emitcap

import (
	"sync"
	"time"
)

const (
	// Window is the rolling window a source's count is kept over.
	Window = time.Minute
	// DefaultPerMin is the limit applied when New is given a non-positive one.
	DefaultPerMin = 60
)

// Cap counts emissions per source in a rolling window.
type Cap struct {
	mu      sync.Mutex
	limit   int
	windows map[string]*window
	now     func() time.Time
}

type window struct {
	start   time.Time
	emitted int
	clipped int
}

// New returns a Cap allowing limit signals per source per Window. A limit <= 0
// means DefaultPerMin.
func New(limit int) *Cap {
	if limit <= 0 {
		limit = DefaultPerMin
	}
	return &Cap{limit: limit, windows: map[string]*window{}, now: time.Now}
}

// Allow takes a batch of n signals for source. It returns how many (a prefix
// of the batch, 0..n) may be emitted and how many have been clipped in this
// window so far. A source under its cap is untouched.
func (c *Cap) Allow(source string, n int) (allowed, clipped int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	w := c.windows[source]
	if w == nil || now.Sub(w.start) >= Window {
		w = &window{start: now}
		c.windows[source] = w
	}
	room := c.limit - w.emitted
	if room <= 0 {
		w.clipped += n
		return 0, w.clipped
	}
	if n <= room {
		w.emitted += n
		return n, w.clipped
	}
	w.clipped += n - room
	w.emitted += room
	return room, w.clipped
}
