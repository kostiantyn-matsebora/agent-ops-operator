//go:build conformance

package conformance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func (f *FakeManager) handleOps(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := OpsRequest{Adapter: q.Get("adapter"), Contract: q.Get("contract")}
	fmt.Sscanf(q.Get("wait"), "%d", &req.Wait)
	if req.Contract != f.ContractVersion {
		req.Refused = true
		f.mu.Lock()
		f.opsRequests = append(f.opsRequests, req)
		f.mu.Unlock()
		writeJSON(w, 400, map[string]string{"error": "contract=" + f.ContractVersion + " is required"})
		return
	}
	f.mu.Lock()
	f.opsRequests = append(f.opsRequests, req)
	if f.rejectOpsAsNonLeader > 0 {
		f.rejectOpsAsNonLeader--
		f.mu.Unlock()
		w.Header().Set(headerVocabulary, "r1")
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(503)
		return
	}
	f.mu.Unlock()
	w.Header().Set(headerVocabulary, "r1")
	wait := req.Wait
	if wait > 30 {
		wait = 30
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	done := make(chan struct{})
	go func() {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Until(deadline)):
		}
		f.mu.Lock()
		f.cond.Broadcast()
		f.mu.Unlock()
		close(done)
	}()
	f.mu.Lock()
	for len(f.queue) == 0 && time.Now().Before(deadline) && r.Context().Err() == nil {
		f.cond.Wait()
	}
	if len(f.queue) == 0 {
		f.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	// A read changes nothing: the op stays offered until acknowledged.
	raw := f.queue[0]
	f.mu.Unlock()
	w.Header().Set(headerContentType, mimeJSON)
	w.WriteHeader(200)
	_, _ = w.Write(raw)
}

func opID(raw json.RawMessage) string {
	var op struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &op)
	return op.ID
}

// handleAck is POST /channel/ops/{id}/ack: the hand-over. The op is never offered
// again; a receipt adapter's op is consumed here, anyone else's awaits a report.
// An op that is not offered answers 404, as the real manager does.
func (f *FakeManager) handleAck(w http.ResponseWriter, r *http.Request) {
	id, adapter := r.PathValue("id"), r.URL.Query().Get("adapter")
	f.mu.Lock()
	if f.failAcks > 0 {
		// The op stays offered: the adapter sees a failed receipt and must
		// be offered the same op again on its next connection.
		f.failAcks--
		f.mu.Unlock()
		writeJSON(w, 500, map[string]string{"error": "ack failed (injected)"})
		return
	}
	idx := -1
	for i, raw := range f.queue {
		if opID(raw) == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		f.mu.Unlock()
		writeJSON(w, 404, map[string]string{"error": "no such message on the adapter's queues"})
		return
	}
	f.queue = append(f.queue[:idx:idx], f.queue[idx+1:]...)
	f.acks = append(f.acks, id)
	receipt, ttl := f.receiptAdapters[adapter], f.deliveryTTLSeconds
	if receipt {
		f.completions = append(f.completions, Completion{ID: id})
	}
	f.mu.Unlock()
	reply := map[string]any{"ok": true, "consumed": receipt}
	if !receipt {
		reply["deliveryTtlSeconds"] = ttl
	}
	writeJSON(w, 200, reply)
}

// handleOpsStream is the manager's GET /channel/ops/stream for a receipt
// adapter: every op offered and not yet acknowledged, once per connection, then
// each new one, as an SSE event. Nothing is claimed: an op the adapter never
// acknowledges is pushed again on the next connection.
func (f *FakeManager) handleOpsStream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := OpsRequest{Adapter: q.Get("adapter"), Contract: q.Get("contract"), Stream: true}
	f.mu.Lock()
	f.opsRequests = append(f.opsRequests, req)
	reject := f.rejectOpsAsNonLeader > 0
	if reject {
		f.rejectOpsAsNonLeader--
	}
	f.mu.Unlock()
	if req.Contract != f.ContractVersion {
		writeJSON(w, 400, map[string]string{"error": "contract=" + f.ContractVersion + " is required"})
		return
	}
	if reject {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(503)
		return
	}
	w.Header().Set(headerVocabulary, "r1")
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	flusher := w.(http.Flusher)
	flusher.Flush()
	pushed := map[string]bool{}
	for r.Context().Err() == nil {
		f.mu.Lock()
		if f.rejectOpsAsNonLeader > 0 {
			// A leader change drops the connection a non-leader was proxying.
			f.mu.Unlock()
			return
		}
		var due []json.RawMessage
		seen := map[string]int{}
		for _, raw := range f.queue {
			// An op queued twice (at-least-once) is two messages with one id.
			id := opID(raw)
			key := fmt.Sprintf("%s#%d", id, seen[id])
			seen[id]++
			if !pushed[key] {
				pushed[key] = true
				due = append(due, raw)
			}
		}
		f.mu.Unlock()
		for _, raw := range due {
			fmt.Fprintf(w, "event: op\nid: %s\ndata: %s\n\n", opID(raw), raw)
			flusher.Flush()
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *FakeManager) handleDone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ThreadID string `json:"threadId"`
		Error    string `json:"error"`
	}
	raw, _ := io.ReadAll(r.Body)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	f.mu.Lock()
	f.completions = append(f.completions, Completion{ID: r.PathValue("id"), ThreadID: body.ThreadID, Error: body.Error})
	f.doneCalls = append(f.doneCalls, r.PathValue("id"))
	f.mu.Unlock()
	w.WriteHeader(204)
}

// handleWork mirrors handleOps: a long-poll that dequeues one work unit, or
// answers 204 once wait (clamped to 30s, same as the real contract) elapses
// with nothing queued.
func (f *FakeManager) handleWork(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := WorkRequest{Convo: q.Get("convo"), Pod: q.Get("pod")}
	fmt.Sscanf(q.Get("wait"), "%d", &req.Wait)
	f.mu.Lock()
	f.workRequests = append(f.workRequests, req)
	f.mu.Unlock()
	if req.Convo == "" {
		writeJSON(w, 400, map[string]string{"error": "missing convo"})
		return
	}
	wait := req.Wait
	if wait > 30 {
		wait = 30
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	done := make(chan struct{})
	go func() {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Until(deadline)):
		}
		f.mu.Lock()
		f.cond.Broadcast()
		f.mu.Unlock()
		close(done)
	}()
	f.mu.Lock()
	for len(f.workQueue) == 0 && time.Now().Before(deadline) && r.Context().Err() == nil {
		f.cond.Wait()
	}
	if len(f.workQueue) == 0 {
		f.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	raw := f.workQueue[0]
	f.workQueue = f.workQueue[1:]
	f.mu.Unlock()
	w.Header().Set(headerContentType, mimeJSON)
	w.WriteHeader(200)
	_, _ = w.Write(raw)
}

// handleWorkDone mirrors handleDone, recording the whole decoded body (so a
// test can assert on exact field PRESENCE — API-5/API-7/API-9) and updating
// the one derived, stateful fact this endpoint keeps about its own body: the
// latest-wins runtimeContextId/brief (API-5).
func (f *FakeManager) handleWorkDone(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	runID, _ := body["runId"].(string)
	convo, _ := body["convo"].(string)
	f.mu.Lock()
	reject := f.rejectWorkDone
	if reject == 0 {
		f.workCompletions = append(f.workCompletions, WorkCompletion{RunID: runID, Convo: convo, Raw: body})
		st := f.workState[convo]
		if v, ok := body["runtimeContextId"].(string); ok && v != "" {
			st.ContextID = v
		}
		if v, ok := body["brief"].(string); ok && v != "" {
			st.Brief = v
		}
		f.workState[convo] = st
	}
	f.mu.Unlock()
	if reject != 0 {
		writeJSON(w, reject, map[string]string{"error": errRejected})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleWorkTrace is POST /work/trace (docs/contracts/runtime.md), the same
// trust boundary as /work/done (design D6: no bearer, trusted at the
// network layer) and fire-and-forget on the runtime's side (RT-6): this
// fake's only two controllable outcomes are an injected 404 (RT-6.1, a run
// the manager no longer knows) and an injected 5xx (RT-6, absorbed and
// never retried) — anything else is accepted and fanned out to every
// reachable trace-stream subscriber (MGR-16).
func (f *FakeManager) handleWorkTrace(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var batch struct {
		Events []map[string]any `json:"events"`
	}
	_ = json.Unmarshal(raw, &batch)

	f.mu.Lock()
	status := f.traceStatusLocked(batch.Events)
	f.trace.posts = append(f.trace.posts, TracePost{Events: batch.Events, Status: status})
	if status == http.StatusOK {
		f.fanOutTraceLocked(batch.Events)
	}
	f.mu.Unlock()

	if status != http.StatusOK {
		writeJSON(w, status, map[string]string{"error": errRejected})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// traceStatusLocked decides what a batch is answered with: an across-the-board
// injected status wins over a per-run 404, since RejectWorkTrace models a
// manager that is down, not merely one run it no longer knows.
func (f *FakeManager) traceStatusLocked(events []map[string]any) int {
	if f.trace.rejectCode != 0 {
		return f.trace.rejectCode
	}
	for _, e := range events {
		runID, _ := e["runId"].(string)
		if f.trace.rejectRuns[runID] {
			return http.StatusNotFound
		}
	}
	return http.StatusOK
}

// fanOutTraceLocked delivers each event to every subscriber that may see it:
// every stateAccess one, and any other whose adapter is bound to the
// event's own conversation (MGR-17). A full subscriber queue drops the
// event rather than block the runtime or another subscriber (OPS-27).
func (f *FakeManager) fanOutTraceLocked(events []map[string]any) {
	for _, e := range events {
		convo, _ := e["convo"].(string)
		body, err := json.Marshal(e)
		if err != nil {
			continue
		}
		frame := []byte(fmt.Sprintf("event: trace\ndata: %s\n\n", body))
		for _, sub := range f.trace.subs {
			if !sub.stateAccess && !f.traceReachesLocked(sub.adapter, convo) {
				continue
			}
			select {
			case sub.ch <- frame:
			default:
			}
		}
	}
}

// traceReachesLocked reports whether adapter is bound to convo's own
// conversation, the bound-channel half of MGR-17's reach rule. The "members
// it caused" half is out of this fake's scope (trace_test.go's own doc
// comment): the manager-side TraceReach.Allows carries that rule's own unit
// tests already.
func (f *FakeManager) traceReachesLocked(adapter, convo string) bool {
	name, ok := f.convsByID[convo]
	if !ok {
		return false
	}
	rec, ok := f.convs[name]
	if !ok {
		return false
	}
	spec, _ := rec["spec"].(map[string]any)
	refs, _ := spec["channelRefs"].([]any)
	for _, raw := range refs {
		ref, _ := raw.(map[string]any)
		if ref["name"] == adapter {
			return true
		}
	}
	return false
}

// handleChannelTraceStream is GET /channel/trace/stream
// (docs/contracts/channel-adapter.md): SSE only, no resume point (OPS-27).
// Opening it IS the opt-in (OPS-28), recorded in traceStreamRequests so a
// test can assert an adapter that never calls this route owes nothing new.
func (f *FakeManager) handleChannelTraceStream(w http.ResponseWriter, r *http.Request) {
	adapter := r.URL.Query().Get("adapter")
	if adapter == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "adapter is required"})
		return
	}
	sub := &traceSubscriber{adapter: adapter, ch: make(chan []byte, 64)}
	f.mu.Lock()
	f.trace.streamRequests = append(f.trace.streamRequests, adapter)
	sub.stateAccess = f.trace.stateAccess[adapter]
	f.trace.subs = append(f.trace.subs, sub)
	f.mu.Unlock()
	defer f.removeTraceSub(sub)

	w.Header().Set(headerContentType, mimeEventStream)
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case frame := <-sub.ch:
			_, _ = w.Write(frame)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

// removeTraceSub drops sub from the fan-out list once its connection ends.
func (f *FakeManager) removeTraceSub(sub *traceSubscriber) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, s := range f.trace.subs {
		if s == sub {
			f.trace.subs = append(f.trace.subs[:i], f.trace.subs[i+1:]...)
			return
		}
	}
}

// handleSignalInbound records the post and, when it is accepted at the
// transport level, runs the reply-lane simulation (replylane.go): an
// addressed signal (one carrying conversationId) is validated against
// evaluateReplyLocked, mirroring internal/httpapi/replysignal.go's
// resolveReply, and an unaddressed one is silently withheld while
// cooldownBlocking holds for its source — both fire-and-forget, exactly as
// the real manager never reports either outcome over this response.
func (f *FakeManager) handleSignalInbound(w http.ResponseWriter, r *http.Request) {
	var post SignalPost
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &post)
	post.Bearer = strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	post.Rejected = f.rejectSignals != 0
	f.signalPosts = append(f.signalPosts, post)
	reject := f.rejectSignals
	if reject == 0 {
		f.applyReplyLaneLocked(post)
	}
	f.mu.Unlock()
	if reject != 0 {
		writeJSON(w, reject, map[string]string{"error": errRejected})
		return
	}
	writeJSON(w, 200, map[string]any{"queued": len(post.Signals)})
}

func (f *FakeManager) handleStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ready   bool   `json:"ready"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	f.statusReports = append(f.statusReports, StatusReport{Name: r.PathValue("name"), Ready: in.Ready, Reason: in.Reason, Message: in.Message})
	f.mu.Unlock()
	w.WriteHeader(204)
}

func (f *FakeManager) stateGet(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("channel")
		if name == "" {
			name = r.PathValue("source")
		}
		f.mu.Lock()
		v := f.state[kind+"/"+name+"/"+r.PathValue("key")]
		f.mu.Unlock()
		writeJSON(w, 200, map[string]string{"value": v})
	}
}

func (f *FakeManager) statePut(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("channel")
		if name == "" {
			name = r.PathValue("source")
		}
		var in struct {
			Value string `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.state[kind+"/"+name+"/"+r.PathValue("key")] = in.Value
		f.mu.Unlock()
		w.WriteHeader(204)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set(headerContentType, mimeJSON)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// SetConversation stores (or replaces) a Conversation record, in the wire
// shape /state/conversations serves ({name,id,revision,createdAt,
// deletionRequestedAt,spec,status}), and broadcasts it as a `put` frame.
func (f *FakeManager) SetConversation(name, id string, spec, status map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.convs == nil {
		f.convs = map[string]map[string]any{}
	}
	f.convRev++
	rec := map[string]any{"name": name, "id": id, "revision": fmt.Sprint(f.convRev),
		"createdAt": "2026-01-01T00:00:00Z", "deletionRequestedAt": nil, "spec": spec, "status": status}
	f.convs[name] = rec
	if f.convsByID == nil {
		f.convsByID = map[string]string{}
	}
	f.convsByID[id] = name
	body, _ := json.Marshal(rec)
	frame := []byte(fmt.Sprintf("event: put\nid: %d\ndata: %s\n\n", f.convRev, body))
	for _, ch := range f.stateWatch {
		select {
		case ch <- frame:
		default:
		}
	}
}

// FailConversationRead makes GET /state/conversations/{name} answer status
// until ClearConversationRead; the listing and stream are unaffected.
func (f *FakeManager) FailConversationRead(name string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateFail == nil {
		f.stateFail = map[string]int{}
	}
	f.stateFail[name] = status
}

func (f *FakeManager) ClearConversationRead(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.stateFail, name)
}

func (f *FakeManager) stateList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	items := make([]any, 0, len(f.convs))
	for _, rec := range f.convs {
		items = append(items, rec)
	}
	rev := fmt.Sprint(f.convRev)
	f.mu.Unlock()
	writeJSON(w, 200, map[string]any{"revision": rev, "items": items})
}

func (f *FakeManager) stateOne(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	f.mu.Lock()
	status, failing := f.stateFail[name]
	rec, ok := f.convs[name]
	f.mu.Unlock()
	switch {
	case failing:
		writeJSON(w, status, map[string]string{"error": "injected"})
	case !ok:
		writeJSON(w, 404, map[string]string{"error": "not found"})
	default:
		writeJSON(w, 200, rec)
	}
}

func (f *FakeManager) stateStream(w http.ResponseWriter, r *http.Request) {
	ch := make(chan []byte, 16)
	f.mu.Lock()
	f.stateWatch = append(f.stateWatch, ch)
	f.mu.Unlock()
	w.Header().Set(headerContentType, mimeEventStream)
	w.WriteHeader(200)
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case frame := <-ch:
			w.Write(frame)
			if fl != nil {
				fl.Flush()
			}
		}
	}
}
