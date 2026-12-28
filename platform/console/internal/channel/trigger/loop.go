// Package trigger is the console channel adapter's door: the loops that read the
// manager's op stream and re-read the served channels, and hand what they get to
// the handlers.
package trigger

import (
	"context"
	"log"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

// Pacing. Variables so a test can shorten them.
var (
	StreamBackoffInitial     = time.Second      //nolint:gochecknoglobals // tests shorten it
	StreamBackoffMax         = 30 * time.Second //nolint:gochecknoglobals // tests shorten it
	ChannelRefreshInterval   = 60 * time.Second //nolint:gochecknoglobals // tests shorten it
	ChannelBootstrapInterval = time.Second      //nolint:gochecknoglobals // tests shorten it
)

// Stream is the manager's op stream.
type Stream interface {
	StreamOps(ctx context.Context, adapter string, onVocabulary func(string), handle func(*contract.Op) error) error
}

// OpHandler applies one op and acknowledges it.
type OpHandler interface {
	Handle(ctx context.Context, op *contract.Op) error
	NoteVocabularyRevision(revision string)
}

// ServeOps reads the stream until ctx ends, reconnecting with a bounded backoff.
// After a drop the manager offers again whatever was not acknowledged, so there
// is no cursor to keep.
func ServeOps(ctx context.Context, adapter string, stream Stream, h OpHandler) {
	backoff := StreamBackoffInitial
	for ctx.Err() == nil {
		delivered := false
		err := stream.StreamOps(ctx, adapter, h.NoteVocabularyRevision, func(op *contract.Op) error {
			delivered = true
			return h.Handle(ctx, op)
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("ops stream: %v; reconnecting", err)
		}
		if delivered {
			backoff = StreamBackoffInitial
		}
		if ctx.Err() == nil {
			core.SleepCtx(ctx, backoff)
			backoff = min(backoff*2, StreamBackoffMax)
		}
	}
}

// Refresher re-reads the served channels.
type Refresher interface {
	Refresh(ctx context.Context)
	Serving() bool
}

// RefreshChannels re-reads the served channels until ctx ends: FAST while none
// has resolved, then at the steady cadence. A flat minute was both, and made a
// fresh install serve the wrong auth mode for a full minute.
func RefreshChannels(ctx context.Context, r Refresher) {
	for ctx.Err() == nil {
		wait := ChannelRefreshInterval
		if !r.Serving() {
			wait = ChannelBootstrapInterval
		}
		core.SleepCtx(ctx, wait)
		if ctx.Err() == nil {
			r.Refresh(ctx)
		}
	}
}
