//go:build conformance

package conformance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// The manager's work endpoints as the input-consumer calls them (design
// conversation-inputs-on-convoy-queues, D6/D12; docs/contracts/runtime.md):
//
//	GET  /work?convo=&pod=&consumer=&wait=   claim the next unit, with leaseMs
//	POST /work/renew                         keep the claim
//	POST /work/failed                        give it back as failed
//	POST /work/done                          settle it (fakemanager.go)
//
// A conversation holds ONE claim at a time. The same consumer asking again
// gets the same unit and run id; another consumer is told there is no work. A
// failed attempt puts the unit back at the head of the queue, as the bus
// redelivers it, so a test sees the attempt and the next delivery alike.

const (
	// defaultWorkLeaseMs is the bus-wide lease the fake reports. Long enough
	// that a test which does not care never sees a lapse.
	defaultWorkLeaseMs = 30000
	maxWorkWaitSeconds = 30
	// errConsumerRequired is the answer the real manager gives a runtime that
	// still polls for itself (internal/httpapi/workclaim.go).
	// redeliveredSuffix is what a redelivery adds to the run id.
	redeliveredSuffix   = "-again"
	errConsumerRequired = "consumer required; this manager speaks runtime contract 6.0.0 (run API)"
)

// failureReason is the shape the real manager accepts as a failure reason.
var failureReason = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// heldWork is the claim a conversation holds.
type heldWork struct {
	runID    string
	consumer string
	unit     map[string]any
}

// WorkRenewal is one POST /work/renew the fake answered 200.
type WorkRenewal struct {
	Convo, RunID, Consumer string
	At                     time.Time
}

// WorkFailure is one POST /work/failed the fake accepted.
type WorkFailure struct {
	Convo, RunID, Consumer, Reason, Detail string
}

// QueueWork queues one work unit, as raw JSON, to be served on the next
// GET /work long-poll. Mirrors QueueOp.
func (f *FakeManager) QueueWork(unit map[string]any) {
	raw, _ := json.Marshal(unit)
	f.mu.Lock()
	f.workQueue = append(f.workQueue, raw)
	if convo, _ := unit["convo"].(string); convo != "" {
		f.workConvos[convo] = true
	}
	f.cond.Broadcast()
	f.mu.Unlock()
}

// SetWorkLeaseMs sets the leaseMs every claim answers.
func (f *FakeManager) SetWorkLeaseMs(ms int) {
	f.mu.Lock()
	f.workLeaseMs = ms
	f.mu.Unlock()
}

// ClearWork drops every queued unit, so a test that provoked failures (each
// puts the unit back) can stop the redelivery.
func (f *FakeManager) ClearWork() {
	f.mu.Lock()
	f.workQueue = nil
	f.cond.Broadcast()
	f.mu.Unlock()
}

// LoseClaim takes convo's claim away as the bus does when a lease lapses: the
// unit is back in the queue and the holder's next renewal is refused.
func (f *FakeManager) LoseClaim(convo string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h := f.workHeld[convo]; h != nil {
		delete(f.workHeld, convo)
		f.redeliverLocked(h.unit)
	}
}

// WorkRenewals returns every renewal answered 200, in order.
func (f *FakeManager) WorkRenewals() []WorkRenewal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkRenewal{}, f.workRenewals...)
}

// WorkFailures returns every accepted POST /work/failed, in order.
func (f *FakeManager) WorkFailures() []WorkFailure {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkFailure{}, f.workFailures...)
}

// redeliverLocked puts a unit whose claim ended without settling back at the
// head of the queue under a new run id, as every dispatch of the input mints
// one. The caller holds f.mu.
func (f *FakeManager) redeliverLocked(unit map[string]any) {
	again := make(map[string]any, len(unit))
	for k, v := range unit {
		again[k] = v
	}
	again["runId"] = fmt.Sprint(unit["runId"]) + redeliveredSuffix
	raw, _ := json.Marshal(again)
	f.workQueue = append([]json.RawMessage{raw}, f.workQueue...)
	f.cond.Broadcast()
}

// releaseClaimLocked ends convo's claim when it is the run's. The caller holds f.mu.
func (f *FakeManager) releaseClaimLocked(convo, runID string) {
	if h := f.workHeld[convo]; h != nil && h.runID == runID {
		delete(f.workHeld, convo)
		f.cond.Broadcast()
	}
}

// handleWork is a long poll that claims the next unit for a consumer, or
// answers 204 once wait (clamped to 30s, as the real contract does) passes
// with nothing to hand over.
func (f *FakeManager) handleWork(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := WorkRequest{Convo: q.Get("convo"), Pod: q.Get("pod"), Consumer: q.Get("consumer")}
	req.Wait, _ = strconv.Atoi(q.Get("wait"))
	f.mu.Lock()
	f.workRequests = append(f.workRequests, req)
	f.mu.Unlock()
	if req.Convo == "" {
		writeJSON(w, 400, map[string]string{"error": "missing convo"})
		return
	}
	if req.Consumer == "" {
		writeJSON(w, 400, map[string]string{"error": errConsumerRequired})
		return
	}
	deadline := time.Now().Add(time.Duration(min(req.Wait, maxWorkWaitSeconds)) * time.Second)
	stop := make(chan struct{})
	defer close(stop)
	go func() { // wake the wait when the caller leaves or the deadline passes
		select {
		case <-r.Context().Done():
		case <-time.After(time.Until(deadline)):
		case <-stop:
			return
		}
		f.mu.Lock()
		f.cond.Broadcast()
		f.mu.Unlock()
	}()
	f.mu.Lock()
	unit, ok := f.claimLocked(req, deadline, r)
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set(headerContentType, mimeJSON)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(unit)
}

// claimLocked waits for a unit this consumer may hold. The caller holds f.mu.
func (f *FakeManager) claimLocked(req WorkRequest, deadline time.Time, r *http.Request) (json.RawMessage, bool) {
	for {
		if h := f.workHeld[req.Convo]; h != nil && h.consumer == req.Consumer {
			return f.withLease(h.unit), true // the same consumer asking again: its own held unit
		}
		if f.workHeld[req.Convo] == nil && len(f.workQueue) > 0 {
			var unit map[string]any
			_ = json.Unmarshal(f.workQueue[0], &unit)
			f.workQueue = f.workQueue[1:]
			runID, _ := unit["runId"].(string)
			f.workHeld[req.Convo] = &heldWork{runID: runID, consumer: req.Consumer, unit: unit}
			f.workConvos[req.Convo] = true
			return f.withLease(unit), true
		}
		if !time.Now().Before(deadline) || r.Context().Err() != nil {
			return nil, false
		}
		f.cond.Wait()
	}
}

// withLease is the unit as the manager sends it: the work unit plus leaseMs.
func (f *FakeManager) withLease(unit map[string]any) json.RawMessage {
	out := make(map[string]any, len(unit)+1)
	for k, v := range unit {
		out[k] = v
	}
	out["leaseMs"] = f.workLeaseMs
	raw, _ := json.Marshal(out)
	return raw
}

// heldRef is the body of renew and failed.
type heldRef struct {
	Convo    string `json:"convo"`
	RunID    string `json:"runId"`
	Consumer string `json:"consumer"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail"`
}

// resolveClaimLocked answers the way the real manager's heldClaim does: 400
// for a missing field, 404 for an unknown conversation, 409 with a reason for
// a claim that is not the caller's. The caller holds f.mu.
func (f *FakeManager) resolveClaimLocked(w http.ResponseWriter, ref heldRef) bool {
	if ref.Convo == "" || ref.RunID == "" || ref.Consumer == "" {
		writeJSON(w, 400, map[string]string{"error": "convo, runId and consumer are required"})
		return false
	}
	h := f.workHeld[ref.Convo]
	switch {
	case !f.workConvos[ref.Convo]:
		writeJSON(w, 404, map[string]string{"error": "conversation not found"})
	case h == nil:
		refuse(w, "lease-lost", ref.Convo+" holds no run")
	case h.runID != ref.RunID:
		refuse(w, "wrong-run", "the run held on "+ref.Convo+" is not "+ref.RunID)
	case h.consumer != ref.Consumer:
		refuse(w, "wrong-consumer", "the run held on "+ref.Convo+" belongs to another consumer")
	default:
		return true
	}
	return false
}

func refuse(w http.ResponseWriter, reason, msg string) {
	writeJSON(w, 409, map[string]string{"error": msg, "reason": reason})
}

func decodeHeldRef(w http.ResponseWriter, r *http.Request) (heldRef, bool) {
	var ref heldRef
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err := json.Unmarshal(raw, &ref); err != nil {
		writeJSON(w, 400, map[string]string{"error": "malformed body"})
		return ref, false
	}
	return ref, true
}

func (f *FakeManager) handleWorkRenew(w http.ResponseWriter, r *http.Request) {
	ref, ok := decodeHeldRef(w, r)
	if !ok {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.resolveClaimLocked(w, ref) {
		return
	}
	f.workRenewals = append(f.workRenewals, WorkRenewal{Convo: ref.Convo, RunID: ref.RunID, Consumer: ref.Consumer, At: time.Now()})
	writeJSON(w, 200, map[string]int{"leaseMs": f.workLeaseMs})
}

func (f *FakeManager) handleWorkFailed(w http.ResponseWriter, r *http.Request) {
	ref, ok := decodeHeldRef(w, r)
	if !ok {
		return
	}
	if !failureReason.MatchString(ref.Reason) {
		writeJSON(w, 400, map[string]string{"error": "reason must be a lower-case word such as timeout, cancelled, harness-exited or run-lost"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.resolveClaimLocked(w, ref) {
		return
	}
	f.workFailures = append(f.workFailures, WorkFailure(ref))
	unit := f.workHeld[ref.Convo].unit
	delete(f.workHeld, ref.Convo)
	f.redeliverLocked(unit)
	writeJSON(w, 200, map[string]string{})
}
