//go:build conformance

package conformance

// traceFakeState is everything FakeManager tracks about POST /work/trace and
// GET /channel/trace/stream, grouped under one embedded field so fakemanager.go
// stays under the size limit the rest of this package's state lives inside.
type traceFakeState struct {
	// rejectCode forces every POST /work/trace to answer with this status
	// (0 = accept) — RT-6's injected manager-side failure, which a runtime
	// must absorb and never retry.
	rejectCode int
	// rejectRuns names a run id POST /work/trace answers 404 for — RT-6.1's
	// "the manager no longer knows this run", simulated without an
	// actually-deleted Conversation.
	rejectRuns map[string]bool
	// posts is every POST /work/trace this fake has seen, in order, whatever
	// it answered.
	posts []TracePost
	// stateAccess names an adapter that sees every conversation's trace
	// (MGR-17's `stateAccess: true` row). Absent means bound-channel reach
	// only.
	stateAccess map[string]bool
	// subs is every open GET /channel/trace/stream connection.
	subs []*traceSubscriber
	// streamRequests is the adapter= of every GET /channel/trace/stream call
	// this fake has seen, in order — OPS-28's whole opt-in: an adapter absent
	// here owes nothing new.
	streamRequests []string
}

// TracePost is one POST /work/trace as the fake saw it. Events is the
// decoded "events" array kept whole — like WorkCompletion.Raw, field
// PRESENCE is part of what API-13/API-14 require, which a typed struct with
// omitempty would already have thrown away.
type TracePost struct {
	Events []map[string]any
	Status int // what the fake answered: 200, an injected 404 (RT-6.1) or 5xx (RT-6).
}

// traceSubscriber is one open GET /channel/trace/stream connection
// (docs/contracts/channel-adapter.md).
type traceSubscriber struct {
	adapter     string
	stateAccess bool
	ch          chan []byte
}

// RejectWorkTrace makes every POST /work/trace answer with code (0 accepts)
// — RT-6's injected manager-side failure, which a runtime must drop and
// never retry or let cost the run.
func (f *FakeManager) RejectWorkTrace(code int) {
	f.mu.Lock()
	f.trace.rejectCode = code
	f.mu.Unlock()
}

// RejectWorkTraceRun makes POST /work/trace answer 404 for any batch naming
// runID — RT-6.1's "a run id the manager no longer knows", which must end
// trace sending for that run alone.
func (f *FakeManager) RejectWorkTraceRun(runID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trace.rejectRuns == nil {
		f.trace.rejectRuns = map[string]bool{}
	}
	f.trace.rejectRuns[runID] = true
}

// TracePosts returns every POST /work/trace this fake has seen, in order.
func (f *FakeManager) TracePosts() []TracePost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]TracePost{}, f.trace.posts...)
}

// SetTraceStateAccess marks adapter as a `stateAccess: true` subscriber,
// seeing every conversation's trace (MGR-17) — must be called before that
// adapter's GET /channel/trace/stream connects, since reach is read once at
// connect time, exactly as a real ChannelAdapter's stateAccess is read once
// per connection.
func (f *FakeManager) SetTraceStateAccess(adapter string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trace.stateAccess == nil {
		f.trace.stateAccess = map[string]bool{}
	}
	f.trace.stateAccess[adapter] = true
}

// TraceStreamRequests returns the adapter= of every GET
// /channel/trace/stream call this fake has seen, in order — OPS-28: an
// adapter that never subscribes must never appear here.
func (f *FakeManager) TraceStreamRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.trace.streamRequests...)
}
