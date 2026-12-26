package entrylog

import (
	cryptorand "crypto/rand"
	"encoding/hex"
	"fmt"
	mathrand "math/rand"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// MaxClaimCandidates bounds how many eligible tasks PlanClaim offers in one
// pass. A stale view can lose the race for the first, never for all of them
// at once, so a handful is enough and the rest wait for the next pass.
const MaxClaimCandidates = 16

// Submission is what PlanSubmit decides: either the task already suppressing
// the command id, or the message entry to append.
type Submission struct {
	// Existing is set when the submit is suppressed (design D-4).
	Existing *command.Task
	// Append is the message entry when Existing is nil.
	Append Append
	// Task is the task as it reads once Append lands.
	Task command.Task
}

// PlanSubmit validates req and decides it against the entries applied so far.
// The task's identity is minted here, before the append, and carries no order.
func (l *Log) PlanSubmit(req command.SubmitRequest, now time.Time) (Submission, error) {
	decl, err := l.resolveSubmit(req)
	if err != nil {
		return Submission{}, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	recs := l.byCmd[cmdRef{req.Queue, req.CommandID}]
	window := decl.Policy.DedupWindow
	if t := l.settledSuppressor(recs, req, window, now); t != nil {
		return Submission{Existing: t}, nil
	}
	if t := l.latestSuppressor(recs, req.Kind, window, now); t != nil {
		return Submission{Existing: t}, nil
	}
	msg := Entry{
		Type: TypeMsg, UID: NewUID(), CommandID: req.CommandID, Queue: req.Queue, Kind: req.Kind, Key: req.Key,
		InvocationID: req.InvocationID, At: now, Payload: req.Payload, MaxAttempts: decl.Policy.Attempts,
	}
	rec := &record{msg: msg}
	return Submission{
		Append: Append{Entry: msg, ExpectLast: tail(l.lastMsg[keyRef{req.Queue, req.Key}])},
		Task:   l.fold(rec, now),
	}, nil
}

// resolveSubmit validates req and finds the declaration it runs under.
func (l *Log) resolveSubmit(req command.SubmitRequest) (command.Declaration, error) {
	if req.CommandID == "" || req.Key == "" {
		return command.Declaration{}, fmt.Errorf("%w: CommandID and Key are both required", command.ErrInvalidRequest)
	}
	decl, ok := command.Resolve(l.inventory, req.Queue, req.Kind)
	if !ok {
		return command.Declaration{}, fmt.Errorf("%w: queue=%q kind=%q", command.ErrUnknownQueue, req.Queue, req.Kind)
	}
	return decl, nil
}

// settledSuppressor is the consumed task whose mark still holds req's id for
// the dedup window, or nil. A consumed task has no entries left to fold, and
// a newer task of the id that has come since displaces its mark. The caller
// holds the read lock.
func (l *Log) settledSuppressor(recs []*record, req command.SubmitRequest, window time.Duration, now time.Time) *command.Task {
	t, ok := l.settled[settledRef{req.Queue, req.Kind, req.CommandID}]
	if !ok || !t.Suppresses(now, window) {
		return nil
	}
	if len(recs) != 0 && recs[len(recs)-1].msg.At.After(t.SubmittedAt) {
		return nil
	}
	return &t
}

// latestSuppressor is the latest live task of the id and kind when it still
// suppresses a resubmit, or nil: only the latest task of the id can. The
// caller holds the read lock.
func (l *Log) latestSuppressor(recs []*record, kind command.Kind, window time.Duration, now time.Time) *command.Task {
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].msg.Kind != kind {
			continue
		}
		if t := l.fold(recs[i], now); t.Suppresses(now, window) {
			return &t
		}
		return nil
	}
	return nil
}

// Claim is one offered claim: the entry to append and the task as it reads
// once it lands.
type Claim struct {
	Append Append
	Task   command.Task
}

// PlanClaim offers the oldest eligible tasks of queue, oldest first. A task is
// eligible when it is queued, or retrying with its backoff elapsed, no earlier
// task of its key is unsettled, and its invocation is under its in-flight
// cap. The first that lands wins; the append is conditional on the key's last
// entry, so of two racing claims only one does.
func (l *Log) PlanClaim(queue command.Queue, holder string, now time.Time, lease time.Duration) []Claim {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.planClaims(l.eligible(queue, now, MaxClaimCandidates), holder, now, lease)
}

// PlanClaimKey is PlanClaim over one key's tasks of queue alone: it never
// offers a task of another key, whatever its age. The rest of the rules
// (queued or backed off, the key's earlier tasks settled, the invocation cap)
// are PlanClaim's.
func (l *Log) PlanClaimKey(queue command.Queue, key command.Key, holder string, now time.Time, lease time.Duration) []Claim {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.planClaims(l.eligibleOf(queue, l.byKey[keyRef{queue, key}], now, MaxClaimCandidates), holder, now, lease)
}

func (l *Log) planClaims(cands []candidate, holder string, now time.Time, lease time.Duration) []Claim {
	out := make([]Claim, 0, len(cands))
	for i := range cands {
		out = append(out, l.planClaim(cands[i].rec, cands[i].t, holder, now, lease))
	}
	return out
}

// candidate is an eligible task and its record.
type candidate struct {
	rec *record
	t   command.Task
}

// eligible lists up to limit tasks of queue that may be handed out now, oldest
// first. The caller holds the read lock.
func (l *Log) eligible(queue command.Queue, now time.Time, limit int) []candidate {
	return l.eligibleOf(queue, l.live[queue], now, limit)
}

// eligibleOf is eligible over a subset of the queue's live records, in append
// order. The invocation caps still count every live task of the queue.
func (l *Log) eligibleOf(queue command.Queue, subset []*record, now time.Time, limit int) []candidate {
	live := l.live[queue]
	folded := make(map[*record]command.Task, len(live))
	running := map[string]int{}
	for _, rec := range live {
		t := l.fold(rec, now)
		folded[rec] = t
		if t.State == command.StateRunning && t.InvocationID != "" {
			running[t.InvocationID]++
		}
	}
	var out []candidate
	for _, rec := range subset {
		t := folded[rec]
		if !claimable(t, now) || l.blockedByKey(rec, folded) || l.atCap(t, running) {
			continue
		}
		out = append(out, candidate{rec, t})
		if len(out) == limit {
			break
		}
	}
	return out
}

// Offered lists up to limit tasks of queue a consumer may be handed next,
// oldest first, as they read now: a read, never an entry.
func (l *Log) Offered(queue command.Queue, limit int, now time.Time) []command.Task {
	l.mu.RLock()
	defer l.mu.RUnlock()
	cands := l.eligible(queue, now, limit)
	out := make([]command.Task, 0, len(cands))
	for i := range cands {
		out = append(out, cands[i].t)
	}
	return out
}

// PlanAcknowledge decides the hand-over of the message of command id on queue
// to holder. Exactly one of the results is meaningful: Existing when the message
// is already acknowledged and its lease holds (idempotent), a Claim to append
// otherwise. ErrNotFound when the queue holds no such message, ErrNotOffered when
// it is not currently offered, ErrInvalidRequest on a queue with no DeliveryTTL.
func (l *Log) PlanAcknowledge(queue command.Queue, id command.CommandID, holder string, now time.Time) (Claim, *command.Task, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	recs := l.byCmd[cmdRef{queue, id}]
	if len(recs) == 0 {
		return Claim{}, nil, command.ErrNotFound
	}
	rec := recs[len(recs)-1]
	decl, ok := command.Resolve(l.inventory, rec.msg.Queue, rec.msg.Kind)
	if !ok || decl.Policy.DeliveryTTL <= 0 {
		return Claim{}, nil, fmt.Errorf("%w: queue %q kind %q is not a hand-over queue", command.ErrInvalidRequest, queue, rec.msg.Kind)
	}
	t := l.fold(rec, now)
	if t.State == command.StateRunning && t.Lease != nil {
		return Claim{}, &t, nil
	}
	cands := l.eligible(queue, now, int(^uint(0)>>1))
	for i := range cands {
		if cands[i].rec == rec {
			return l.planClaim(rec, t, holder, now, 0), nil, nil
		}
	}
	return Claim{}, nil, fmt.Errorf("%w: %q on %q is %s", command.ErrNotOffered, id, queue, t.State)
}

func claimable(t command.Task, now time.Time) bool {
	switch t.State {
	case command.StateQueued:
		return true
	case command.StateRetrying:
		return !t.NotBefore.After(now)
	default:
		return false
	}
}

func (l *Log) blockedByKey(cand *record, folded map[*record]command.Task) bool {
	for _, rec := range l.byKey[keyRef{cand.msg.Queue, cand.msg.Key}] {
		if rec == cand {
			return false
		}
		if t, ok := folded[rec]; ok && !t.State.Settled() {
			return true
		}
	}
	return false
}

func (l *Log) atCap(t command.Task, running map[string]int) bool {
	if t.InvocationID == "" {
		return false
	}
	decl, ok := command.Resolve(l.inventory, t.Queue, t.Kind)
	return ok && decl.Policy.InFlightCapPerInvocation > 0 && running[t.InvocationID] >= decl.Policy.InFlightCapPerInvocation
}

// leaseOf is how long a claim under policy p runs: a hand-over queue's
// delivery TTL (a claim there is an acknowledgement, design D-17), else the
// queue's own ack wait, else the bus-wide lease.
func leaseOf(p command.Policy, bus time.Duration) time.Duration {
	switch {
	case p.DeliveryTTL > 0:
		return p.DeliveryTTL
	case p.AckWait > 0:
		return p.AckWait
	}
	return bus
}

func (l *Log) planClaim(rec *record, t command.Task, holder string, now time.Time, lease time.Duration) Claim {
	if decl, ok := command.Resolve(l.inventory, rec.msg.Queue, rec.msg.Kind); ok {
		lease = leaseOf(decl.Policy, lease)
	}
	e := l.descriptor(rec, TypeClaimed, now)
	e.Attempt, e.Token, e.Holder, e.Until = t.Attempt+1, NewLeaseToken(), holder, now.Add(lease)
	claimed := t
	foldEntry(&claimed, e)
	return Claim{Append: Append{Entry: e, ExpectLast: tail(l.lastEv[keyRef{e.Queue, e.Key}])}, Task: claimed}
}

// descriptor starts an entry of kind typ for rec's task, carrying the
// descriptors every entry repeats.
func (l *Log) descriptor(rec *record, typ Type, now time.Time) Entry {
	m := rec.msg
	return Entry{Type: typ, UID: m.UID, CommandID: m.CommandID, Queue: m.Queue, Kind: m.Kind, Key: m.Key, InvocationID: m.InvocationID, At: now}
}

// PlanSettle decides a success. A token that is not the task's live lease,
// including a lapsed one and a task already settled, is ErrLeaseLost and plans
// nothing: a stale completion appends no entry.
func (l *Log) PlanSettle(uid, token string, now time.Time) (Append, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	rec, t, err := l.leased(uid, token, now)
	if err != nil {
		return Append{}, err
	}
	e := l.descriptor(rec, TypeSucceeded, now)
	e.Attempt = t.Attempt
	return Append{Entry: e, ExpectLast: tail(l.lastEv[keyRef{e.Queue, e.Key}])}, nil
}

// Failure is what PlanFail decides: the entry and the task as it reads once
// the entry lands.
type Failure struct {
	Append Append
	Task   command.Task
}

// PlanFail decides one failed attempt. Retryability is derived from code,
// never chosen; exhausting the queue's attempts, or a non-retryable code, ends
// the task dead instead of retrying. The token is checked as PlanSettle checks
// it.
func (l *Log) PlanFail(uid, token string, code command.ErrorCode, detail string, now time.Time) (Failure, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	rec, t, err := l.leased(uid, token, now)
	if err != nil {
		return Failure{}, err
	}
	return l.failure(rec, t, command.ParseErrorCode(string(code)), detail, now), nil
}

func (l *Log) failure(rec *record, t command.Task, code command.ErrorCode, detail string, now time.Time) Failure {
	decl, _ := command.Resolve(l.inventory, t.Queue, t.Kind)
	e := l.descriptor(rec, TypeFailed, now)
	e.Attempt, e.Code, e.Detail = t.Attempt, code, detail
	if Retries(decl.Policy, code, t.Attempt, t.MaxAttempts) {
		e.NotBefore = now.Add(Backoff(decl.Policy.Backoff, t.Attempt))
	} else {
		e.Dead, e.ParkedUntil = true, now.Add(decl.Policy.ParkCoolOff)
	}
	after := t
	foldEntry(&after, e)
	return Failure{Append: Append{Entry: e, ExpectLast: tail(l.lastEv[keyRef{e.Queue, e.Key}])}, Task: after}
}

func (l *Log) leased(uid, token string, now time.Time) (*record, command.Task, error) {
	rec := l.records[uid]
	if rec == nil {
		return nil, command.Task{}, command.ErrNotFound
	}
	t := l.fold(rec, now)
	if t.State != command.StateRunning || t.Lease == nil || t.Lease.Token != token {
		return nil, command.Task{}, command.ErrLeaseLost
	}
	return rec, t, nil
}

// PlanLapsedDeaths offers a dead entry for every task whose lease lapsed with
// its attempts spent. The fold already reads such a task as dead; the entry
// only makes that a fact of the log, so it reaches the dead log and stops
// being re-derived. Appended by a sweep, never needed to read the state.
func (l *Log) PlanLapsedDeaths(now time.Time) []Failure {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var out []Failure
	for _, rec := range l.records {
		if rec.done {
			continue
		}
		t := l.fold(rec, now)
		if t.State != command.StateDead {
			continue
		}
		// fold marked it dead from a lapse, not from an entry, so the running
		// state it lapsed from is what the failure is planned against.
		running := l.foldEntries(rec)
		out = append(out, l.failure(rec, running, command.CodeUnavailable, leaseLapsed, now))
	}
	return out
}

// foldEntries is the task as its entries alone read, with no clock applied.
func (l *Log) foldEntries(rec *record) command.Task {
	m := rec.msg
	t := command.Task{State: command.StateQueued, MaxAttempts: m.MaxAttempts, Queue: m.Queue, Kind: m.Kind}
	for i := range rec.events {
		foldEntry(&t, rec.events[i])
	}
	return t
}

// Retries reports whether a failed attempt under policy p is retried rather
// than ended dead. A hand-over queue (a DeliveryTTL) never retries, whatever
// else its policy says: the adapter owns retry there (design D-17). A NeverDrop
// queue retries every failure, whatever its code and however many attempts were
// spent. Any other queue retries a retryable code with attempts left.
func Retries(p command.Policy, code command.ErrorCode, attempt, maxAttempts int) bool {
	if p.DeliveryTTL > 0 {
		return false
	}
	if p.NeverDrop {
		return true
	}
	return code.Retryable() && attempt < maxAttempts
}

// Backoff is the wait before attempt's retry: Min doubling to Max, jittered
// when the policy says so.
func Backoff(b command.Backoff, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := b.Min
	for i := 1; i < attempt && d < b.Max; i++ {
		d *= 2
	}
	d = max(min(d, b.Max), b.Min)
	if b.Jitter && d > 0 {
		return time.Duration(mathrand.Int63n(int64(d))) + 1 //nolint:gosec // retry jitter, not a security value
	}
	return d
}

// NewUID mints a task's identity before its message is appended.
func NewUID() string { return randomHex(12) }

// NewLeaseToken mints the credential Settle and Fail check.
func NewLeaseToken() string { return randomHex(16) }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := cryptorand.Read(b); err != nil {
		panic(fmt.Errorf("command/entrylog: reading random bytes: %w", err))
	}
	return hex.EncodeToString(b)
}
