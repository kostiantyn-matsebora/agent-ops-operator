package main

import (
	"fmt"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/managerclient"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// The dwell queue: an event's `for` window, and the verification that happens
// at the end of it.
//
// A Kubernetes Event is a point-in-time FACT about an object whose lifecycle is
// churn by design. `for` turns the fact into a STATE claim — "this was true,
// and it is still true N minutes later" — which is the only way to tell a
// readiness probe failing on a pod twenty seconds from Ready apart from one
// that will never be Ready.
//
// Entries are keyed by WORKLOAD, not by object. A rolling Deployment produces
// warnings on several pods for one underlying problem, and the useful output is
// one signal saying "three pods of Deployment/api are unhealthy" rather than
// three signals nobody can correlate.

// verdict is the outcome of re-checking an object at the end of its window.
type verdict int

const (
	verdictGone      verdict = iota // the object no longer exists
	verdictHealthy                  // it exists and recovered
	verdictUnhealthy                // it exists and is still broken
	// verdictUnknown: the kind has no health predicate, so the object cannot
	// be evaluated — rung 2 decides, on recurrence alone.
	verdictUnknown
	// verdictUnreadable: the adapter's OWN view is unreadable — the object
	// cache has not synced, or its reads are denied — so nothing about the
	// object can be evaluated at all. Rung 3: emit, failing open.
	verdictUnreadable
)

// badWaitingReasons are container waiting states that mean broken rather than
// starting. A container merely "ContainerCreating" is not a problem.
var badWaitingReasons = map[string]bool{
	"CrashLoopBackOff":           true,
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"CreateContainerError":       true,
	"CreateContainerConfigError": true,
	"InvalidImageName":           true,
}

// pendingEntry is one workload's accumulating evidence.
type pendingEntry struct {
	source   string
	workload string
	// members are the involved objects seen, keyed "ns/Kind/name".
	members map[string]objectRef
	// reasonCounts is the evidence: how many of each reason.
	reasonCounts map[string]int
	firstSeen    time.Time
	// deadline is set by the FIRST event and never extended. A later event
	// carrying a shorter dwell may SHORTEN it — a strict rule must not be
	// delayed because a lax one happened to arrive first.
	deadline time.Time
	rule     compiledRule
	// lastSeen is when the most recent event arrived. It is the whole basis of
	// verification rung 2, for kinds with no health predicate: not WHETHER the
	// event recurred, but whether it was still recurring as the window closed.
	// A boolean here once cost twelve conversations about Longhorn retries
	// that had healed two minutes before the catch-all fired.
	lastSeen time.Time
	// sample is the most recent signal, used as the emitted signal's base so
	// labels, initiationId and title stay exactly as normalize built them —
	// stable across members because every member of this entry shares one
	// (source, namespace, workload), which is what normalize's initiationId
	// is keyed on.
	sample managerclient.Signal
}

type objectRef struct {
	ns, kind, name string
}

// minRefractory floors the quiet period after an entry emits. Without a floor,
// a rule with a short dwell would re-report a persistent problem at the tick
// rate.
const minRefractory = time.Minute

// minEscalationDwell floors how quickly breadth may report.
//
// Escalation SHORTENS the dwell; it does not remove it. An earlier version made
// a broad entry due immediately, and that fires on every ordinary slow rollout:
// three replicas starting together are all legitimately not-Ready for the first
// minute, so "three objects failing" is true and premature at the same time.
// Verified against a real 45-second start — it opened a conversation about a
// deployment that was fine.
const minEscalationDwell = time.Minute

// escalationDivisor sets how much breadth shortens the wait. A tenth of the
// full dwell would be indistinguishable from firing immediately; a half would
// barely help. A quarter turns the default 10m Unhealthy rule into 2m30s —
// four times faster for a real outage, and still long enough that a slow start
// resolves first.
const escalationDivisor = 4

// closingWindowDivisor and minClosingWindow define the CLOSING part of a dwell
// — the tail of the window an event must still be arriving in for rung 2 to
// believe it. A third of the window actually waited, floored at thirty
// seconds: a 3m catch-all believes an event seen in its last minute, a window
// shortened to 1m believes one seen in its last 30s. Derived rather than
// configured, for the same reason escalation's quarter is: the only sensible
// setting is a fraction of `for`, and a knob would document itself as a
// decision an adopter must make. signals/ha/pending.go carries the same two
// numbers, and they are changed together.
const closingWindowDivisor = 3
const minClosingWindow = 30 * time.Second

// closingWindow is how long before `now` the closing part of the window began.
func closingWindow(waited time.Duration) time.Duration {
	w := waited / closingWindowDivisor
	if w < minClosingWindow {
		w = minClosingWindow
	}
	return w
}

// stillRecurring is rung 2: was the event still arriving as the window closed?
// A controller with a live problem keeps re-emitting right up to the deadline;
// a burst that retried for thirty seconds and healed has recurred, and is the
// transient this rung exists to drop.
func (e *pendingEntry) stillRecurring(now time.Time) bool {
	if e.lastSeen.Equal(e.firstSeen) {
		return false // never recurred at all
	}
	return now.Sub(e.lastSeen) <= closingWindow(now.Sub(e.firstSeen))
}

type pendingQueue struct {
	mu      sync.Mutex
	entries map[string]*pendingEntry // key: source + "\x00" + workload
	// emitted is the refractory window: when each key last produced a signal.
	//
	// Without it a broken workload re-reports every few SECONDS. The entry is
	// removed when it emits, the next event immediately opens a fresh one, and
	// escalation makes that one due at once because the same three objects are
	// still failing — so escalation, which exists to report an outage FASTER,
	// turns a persistent outage into a stream. Found in a live smoke test, not
	// in a unit test: it needs a real workload that keeps emitting.
	emitted map[string]time.Time

	// health answers the verification ladder.
	health func(objectRef) verdict
	// emit posts a batch for one source.
	emit func(source string, sigs []managerclient.Signal)
	now  func() time.Time
}

func newPendingQueue(health func(objectRef) verdict, emit func(string, []managerclient.Signal)) *pendingQueue {
	return &pendingQueue{
		entries: map[string]*pendingEntry{},
		emitted: map[string]time.Time{},
		health:  health,
		emit:    emit,
		now:     time.Now,
	}
}

// Add places a matched signal in the queue, coalescing into the workload's
// existing entry when there is one.
func (q *pendingQueue) Add(source string, sig managerclient.Signal, rule compiledRule) {
	q.mu.Lock()
	defer q.mu.Unlock()

	workload := sig.Labels["workload"]
	if workload == "" {
		// Unresolvable workload: fall back to the object so unrelated problems
		// do not merge into one entry.
		workload = sig.Labels["kind"] + "/" + sig.Labels["name"]
	}
	key := source + "\x00" + workload
	now := q.now()

	// Refractory: this workload was reported recently, so there is nothing to
	// add by reporting it again. The manager already collapses repeats
	// (initiationId cooldown) — re-posting only spends round trips.
	if last, ok := q.emitted[key]; ok {
		quiet := rule.dwell
		if quiet < minRefractory {
			quiet = minRefractory
		}
		if now.Sub(last) < quiet {
			return
		}
		delete(q.emitted, key)
	}

	e, ok := q.entries[key]
	if !ok {
		e = &pendingEntry{
			source:       source,
			workload:     workload,
			members:      map[string]objectRef{},
			reasonCounts: map[string]int{},
			firstSeen:    now,
			lastSeen:     now,
			deadline:     now.Add(rule.dwell),
			rule:         rule,
		}
		q.entries[key] = e
	} else {
		e.lastSeen = now
		if d := now.Add(rule.dwell); d.Before(e.deadline) {
			e.deadline = d
		}
		// keep the strictest escalation threshold seen
		if rule.escalate < e.rule.escalate {
			e.rule.escalate = rule.escalate
		}
	}

	ref := objectRef{ns: sig.Labels["namespace"], kind: sig.Labels["kind"], name: sig.Labels["name"]}
	e.members[ref.ns+"/"+ref.kind+"/"+ref.name] = ref
	e.reasonCounts[sig.Labels["alertname"]]++
	e.sample = sig
}

// dueAt is when this entry may be decided.
//
// Escalation exists because a long dwell is right for one flapping pod and
// wrong for an outage: the premise it rests on — one object misbehaving is
// churn — stops holding when several do at once. But breadth alone does not
// distinguish an outage from a rollout, because a rollout ALSO makes every
// replica unready at once. So breadth shortens the wait rather than removing
// it, and the shortened wait still has to be long enough for a normal start to
// finish.
func (e *pendingEntry) dueAt() time.Time {
	if len(e.members) < e.rule.escalate {
		return e.deadline
	}
	esc := e.rule.dwell / escalationDivisor
	if esc < minEscalationDwell {
		esc = minEscalationDwell
	}
	if esc > e.rule.dwell {
		esc = e.rule.dwell // never delay a rule that is already stricter
	}
	if d := e.firstSeen.Add(esc); d.Before(e.deadline) {
		return d
	}
	return e.deadline
}

// due returns the entries ready to be decided.
func (q *pendingQueue) due(now time.Time) []*pendingEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []*pendingEntry
	for key, e := range q.entries {
		if !now.Before(e.dueAt()) {
			out = append(out, e)
			delete(q.entries, key)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].workload < out[j].workload })
	return out
}

// Flush decides every due entry and emits the survivors.
func (q *pendingQueue) Flush(now time.Time) {
	bySource := map[string][]managerclient.Signal{}
	for _, e := range q.due(now) {
		sig, ok := q.decide(e, now)
		if !ok {
			continue
		}
		// Start this key's refractory window. An entry that DROPPED starts
		// none: it reported nothing, so there is nothing to be quiet about.
		q.mu.Lock()
		q.emitted[e.source+"\x00"+e.workload] = now
		for k, t := range q.emitted {
			if now.Sub(t) > time.Hour {
				delete(q.emitted, k)
			}
		}
		q.mu.Unlock()
		bySource[e.source] = append(bySource[e.source], sig)
	}
	for source, sigs := range bySource {
		q.emit(source, sigs)
	}
}

// decide runs the verification ladder over an entry's members.
//
//	rung 1  a member has a health predicate   -> is it still unhealthy?
//	rung 2  no predicate                      -> was it STILL RECURRING at the close?
//	rung 3  the adapter's own view unreadable -> EMIT (fail open)
//
// Rung 2 is not an existence check, either way: whether a predicate-less
// object still exists — or whether that can be determined — is not evidence
// of a live problem. Rung 3 is about the ADAPTER, never a kind: its own outage
// must never read as a clean bill of health.
//
// An entry survives if ANY member is still unhealthy: a Deployment with one
// broken pod out of three is a broken Deployment.
func (q *pendingQueue) decide(e *pendingEntry, now time.Time) (managerclient.Signal, bool) {
	anyUnhealthy, anyUnknown, anyUnreadable := false, false, false
	for _, ref := range e.members {
		switch q.health(ref) {
		case verdictUnhealthy:
			anyUnhealthy = true
		case verdictUnknown:
			anyUnknown = true
		case verdictUnreadable:
			anyUnreadable = true
		case verdictGone, verdictHealthy:
			// this member resolved itself — the rollout case
		}
	}

	note := ""
	switch {
	case anyUnhealthy:
		// rung 1: confirmed still broken
	case anyUnreadable:
		// rung 3: the object cache could not be consulted at the close
		note = "the object cache was unreadable at the close — emitted unverified, failing open"
		log.Printf("dwell: %s emitted unverified — object cache unreadable at the close", e.workload)
	case anyUnknown && e.stillRecurring(now):
		// rung 2: no predicate, but it was still happening at the close — live
	case anyUnknown:
		// rung 2: no predicate and it went quiet before the close — it stopped.
		// Logged because this is the one drop a reader cannot reconstruct from
		// the object: it looks exactly like the live case until the timeline
		// is on the record.
		log.Printf("dwell: %s dropped as quiet — last event %s before the window closed (waited %s)",
			e.workload, now.Sub(e.lastSeen).Round(time.Second), now.Sub(e.firstSeen).Round(time.Second))
		return managerclient.Signal{}, false
	default:
		// every member is gone or healthy: churn
		return managerclient.Signal{}, false
	}

	sig := e.sample
	sig.Payload = e.evidence(now, note)
	if len(e.members) > 1 {
		sig.Title = fmt.Sprintf("%s (%d objects)", sig.Title, len(e.members))
	}
	return sig, true
}

// evidence renders the accumulated burst. This is the reason dwell is a
// feature rather than only a filter: what emits carries strictly more than the
// N separate signals it replaced.
//
// note, when set, states how the entry was verified where that departs from
// the ordinary ladder — the fail-open rung, which a reader must be able to
// tell apart from a confirmed problem.
func (e *pendingEntry) evidence(now time.Time, note string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s — unhealthy for %s\n\n", e.workload, now.Sub(e.firstSeen).Round(time.Second))

	reasons := make([]string, 0, len(e.reasonCounts))
	for r := range e.reasonCounts {
		reasons = append(reasons, r)
	}
	sort.Slice(reasons, func(i, j int) bool {
		if e.reasonCounts[reasons[i]] != e.reasonCounts[reasons[j]] {
			return e.reasonCounts[reasons[i]] > e.reasonCounts[reasons[j]]
		}
		return reasons[i] < reasons[j]
	})
	for _, r := range reasons {
		fmt.Fprintf(&b, "  %-24s ×%d\n", r, e.reasonCounts[r])
	}

	names := make([]string, 0, len(e.members))
	for _, ref := range e.members {
		names = append(names, ref.kind+"/"+ref.name)
	}
	sort.Strings(names)
	fmt.Fprintf(&b, "\n  objects (%d): %s\n", len(names), strings.Join(names, ", "))
	fmt.Fprintf(&b, "  first seen %s, still true at %s\n",
		e.firstSeen.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "  last seen %s before the window closed\n", now.Sub(e.lastSeen).Round(time.Second))
	if note != "" {
		fmt.Fprintf(&b, "  verification: %s\n", note)
	}
	if len(e.sample.Payload) > 0 {
		fmt.Fprintf(&b, "\nmost recent event:\n%s\n", e.sample.Payload)
	}
	return b.String()
}

// health is the adapter's verification ladder over the object cache.
//
// Only Pod carries a health predicate. Node, Job, PVC and every other kind fall
// to rung 2 (recurrence), deliberately, and BEFORE any cache read: whether such
// an object is present, absent or undeterminable must not change its verdict.
// Giving Job and PVC predicates would mean watching them — more external RBAC
// grants — and Node is cached for drain awareness only, its entry keeping no
// status to judge. The reasons that concern those kinds (NodeNotReady, disk
// pressure, BackoffLimitExceeded) ship with `for: 0` and so are never verified
// at all.
//
// For a Pod the adapter's own view comes first: no cache, a pods/replicasets
// grant found missing, or no landed pod list covering the pod's namespace all
// answer unreadable (rung 3) — a pod absent from a cache that could not have
// listed it is not gone.
func (a *adapter) health(ref objectRef) verdict {
	if ref.kind != "Pod" {
		return verdictUnknown
	}
	if a.cache == nil || a.accessErr.Load() != nil {
		return verdictUnreadable
	}
	oi, known := a.cache.Get(ref.ns, ref.kind, ref.name)
	if !known {
		return verdictUnreadable
	}
	if oi == nil {
		return verdictGone
	}
	switch oi.Phase {
	case "Failed":
		return verdictUnhealthy
	case "Succeeded":
		return verdictHealthy
	}
	for _, w := range oi.WaitingReasons {
		if badWaitingReasons[w] {
			return verdictUnhealthy
		}
	}
	if !oi.Ready {
		return verdictUnhealthy
	}
	return verdictHealthy
}
