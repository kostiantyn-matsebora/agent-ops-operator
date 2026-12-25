package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// MaxReadBatch bounds one read report. The blast radius is one screen of
// conversations — the same bound, for the same reason, as bulk close.
const MaxReadBatch = 50

const (
	readMarked  = "marked"
	readSkipped = "skipped"
	readFailed  = "failed"
)

// readTarget is one (reader, watermark) pair owed to one conversation, with the
// request positions it answers.
type readTarget struct {
	reader  string
	at      time.Time
	rewind  bool
	results []int
}

// handleChannelRead answered a channel's own read-mark report directly. See
// handleConversationReopen's doc comment (server.go) for the shared
// migration/retirement story: marking a thread read is a conversation
// command now (POST /command/conversations/read, command.go's
// handleCommandRead and this file's own markThreadRead, which it still
// shares with this retired handler's replacement).
func (s *Server) handleChannelRead(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: marking a thread read is a command",
		Replacement: "POST /command/conversations/read",
	})(w, r)
}

// markThreadRead moves one binding's watermarks forward, or reports why they
// did not, reporting the outcome through setOutcome at each target's request
// positions. setOutcome is a callback rather than a concrete results slice so
// this one implementation serves both /channel/read's readOutcome and
// /command/conversations/read's own commandReadOutcome (channel-output-only)
// — two wire shapes over the identical READ-1 to READ-6 rules.
//
// The monotonic check is made against a STRONG read inside the retry loop, not
// against the listing: a batch resolved a moment ago must not overwrite a
// watermark another reporter advanced in between. It compares against the
// READER's own watermark, so one reader's report is never skipped because
// another reader is further ahead.
func (s *Server) markThreadRead(ctx context.Context, name, channel string, targets []*readTarget, setOutcome func(i int, outcome, reason string)) {
	fail := func(reason string) {
		for _, t := range targets {
			for _, i := range t.results {
				setOutcome(i, readFailed, reason)
			}
		}
	}
	var pending map[*readTarget]bool
	_, err := state.Mutate(ctx, s.Conversations, state.Key(name), func(conv *state.ConversationRecord) error {
		var mutateErr error
		pending, mutateErr = applyReadTargets(name, channel, conv, targets, setOutcome)
		return mutateErr
	})
	if err != nil {
		fail(readFailureReason(err, name))
		return
	}
	// The monotonic check ran against the record the winning write was built
	// from, so a batch resolved a moment ago never overwrites a watermark
	// another reporter advanced in between.
	for target := range pending {
		for _, i := range target.results {
			setOutcome(i, readMarked, "")
		}
	}
}

// applyReadTargets is markThreadRead's own Mutate body, extracted to keep
// markThreadRead itself under the complexity limits (cyclop/gocognit):
// resolves the thread, applies every target through targetAdvances, and
// marks the binding tracked once anything actually advanced.
func applyReadTargets(name, channel string, conv *state.ConversationRecord, targets []*readTarget, setOutcome func(i int, outcome, reason string)) (map[*readTarget]bool, error) {
	t := conv.Thread(channel)
	if t == nil {
		return nil, fmt.Errorf("conversation %q holds no thread on channel %q", name, channel)
	}
	pending := map[*readTarget]bool{}
	for _, target := range targets {
		if !targetAdvances(t, target, setOutcome) {
			continue
		}
		setWatermark(t, target.reader, target.at)
		pending[target] = true
	}
	if len(pending) > 0 {
		// A binding written before this mechanism existed is being read NOW, so
		// it is tracked from here on: leaving it untracked would keep it
		// permanently "read" whatever the watermark said.
		t.ReadTracked = true
	}
	return pending, nil
}

// readFailureReason turns a Mutate error into the reason markThreadRead's
// fail callback reports at every target's result positions.
func readFailureReason(err error, name string) string {
	switch {
	case errors.Is(err, state.ErrNotFound):
		return fmt.Sprintf("conversation %q no longer exists", name)
	case errors.Is(err, state.ErrConflict):
		return fmt.Sprintf("conflict marking thread on %q read: %v", name, err)
	default:
		return err.Error()
	}
}

// targetAdvances reports whether target's report should advance the stored
// watermark, reporting a skip itself (at target's own result positions) when
// it should not.
//
// A REWIND is exempt from the monotonic check by design — "mark unread"
// exists precisely to set a reader's own entry EARLIER than what is stored.
// It still names a reader (refused above otherwise), so it can never reach
// the channel-wide mark.
//
// A reader with no entry inherits the channel-wide mark, so an ORDINARY
// report that would not pass THAT is not an advance for them either.
func targetAdvances(t *state.ThreadBinding, target *readTarget, setOutcome func(i int, outcome, reason string)) bool {
	if target.rewind {
		return true
	}
	cur := t.Watermark(target.reader)
	if cur == nil {
		return true
	}
	curTime, ok := state.ParseWatermark(*cur)
	if !ok || target.at.After(curTime) {
		return true
	}
	for _, i := range target.results {
		setOutcome(i, readSkipped, "the watermark would not advance")
	}
	return false
}

// setWatermark records one reader's mark, or the channel-wide one when no
// reader is named.
//
// A reader report NEVER advances the channel-wide mark: that is the whole point
// of the overlay — one person reading must not clear the badge for colleagues
// who have not.
func setWatermark(t *state.ThreadBinding, reader string, at time.Time) {
	// Full nanosecond precision, preserved as an opaque string rather than run
	// through metav1.Time — see ThreadBinding.ReadAt's comment for why that
	// distinction is the whole fix here.
	formatted := at.UTC().Format(time.RFC3339Nano)
	if reader == "" {
		t.ReadAt = &formatted
		return
	}
	for i := range t.Readers {
		if t.Readers[i].Key == reader {
			t.Readers[i].ReadAt = &formatted
			return
		}
	}
	t.Readers = append(t.Readers, state.ReaderMark{Key: reader, ReadAt: &formatted})
	evictReaders(t, reader)
}

// evictReaders keeps the overlay bounded, dropping the oldest watermark first
// and never the entry just written — evicting the new mark would silently
// discard the report that caused the eviction.
func evictReaders(t *state.ThreadBinding, keep string) {
	for len(t.Readers) > agentopsv1alpha1.MaxReadersPerThread {
		oldest := -1
		for i := range t.Readers {
			if t.Readers[i].Key == keep {
				continue
			}
			if oldest < 0 || readerBefore(t.Readers[i], t.Readers[oldest]) {
				oldest = i
			}
		}
		if oldest < 0 {
			return
		}
		t.Readers = append(t.Readers[:oldest], t.Readers[oldest+1:]...)
	}
}

func readerBefore(a, b state.ReaderMark) bool {
	if a.ReadAt == nil {
		return true
	}
	if b.ReadAt == nil {
		return false
	}
	at, aok := state.ParseWatermark(*a.ReadAt)
	bt, bok := state.ParseWatermark(*b.ReadAt)
	if !aok {
		return true
	}
	if !bok {
		return false
	}
	return at.Before(bt)
}
