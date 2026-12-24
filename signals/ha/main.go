// signal-ha: a signal adapter that turns Home Assistant's log stream into
// conversations. It serves SignalSources whose spec.adapter names its
// SignalAdapter CR, reading each one's Home Assistant instance over that
// instance's WebSocket API — no Kubernetes client, no operator-granted
// permissions, no cluster access of any kind.
//
// Chain of proof for the contract:
//
//	config:   {"endpoint":"https://ha.example.org","levels":["ERROR"],"rules":[...]}
//	credential: AGENTOPS_CRED_<SOURCE>_token, projected by the reconciler
//	cursor:   state key "last-record" via /signal/state (restart-safe)
//	emitting: POST /signal/inbound, kind=alert, initiationId "<source>@<logger>@<file:line>"
//	          for a zero-dwell rule, "<source>@<integration>" for a dwelled one
//
// The adapter mints each signal's initiationId and applies no cooldown. What
// it keeps is its restart cursor and, per record, the timestamp of the last
// occurrence it considered — so one occurrence is considered once whichever
// of the two arrival paths brings it. Cooldown and routing are manager-side,
// keyed on that id, which is why it keys on the LOGGER and SOURCE LOCATION —
// Home Assistant's own deduplication key — or on the integration a dwell
// coalesces under, and never on the occurrence.
//
// Run single-instance (the reconciler's singleton default): two sessions would
// double-post every record.
//
// The log is one of five surfaces the instance reports on. Beside it, on the
// same source and through the same rules: config entry state and the issue
// registry (read on the fifteen-second sweep), and fault sensors and pending
// updates (read from the house's states once a minute). Each condition is
// shaped as a record by surfaces.go and labelled `surface=`; a per-surface
// standing set feeds it to consider once on appearance. Every surface is
// switchable under spec.config.surfaces, and one that is off is never read.
//
// Environment: MANAGER_URL, ADAPTER_TOKEN, ADAPTER_NAME (default
// "home-assistant"), EMIT_PER_MINUTE.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/emitcap"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/env"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/managerclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/pending"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/sleep"
)

const (
	cursorKey      = "last-record"
	refreshEvery   = 30 * time.Second
	connectBackoff = 10 * time.Second
	maxBatchPerSrc = 50
	// dwellTick is how often closed windows are decided. Fine enough that a
	// `for: 30s` rule is not meaningfully delayed, coarse enough to cost
	// nothing when the queue is empty.
	dwellTick = 5 * time.Second
	// pollEvery is how often a connected source's log listing is read and
	// what is newer than the cursor is considered. THE LISTING IS THE SOURCE
	// OF RECORDS, not the event: Home Assistant fires `system_log_event`
	// only under `system_log: fire_event: true`, off by default, and an
	// adapter that waited for it saw the log once per reconnect and nothing
	// in between. A constant rather than a knob: fifty small objects every
	// fifteen seconds cost nothing measurable on either side, a `for: 0`
	// rule gains at most this much latency, and every dwelled rule is
	// measured in minutes.
	pollEvery = 15 * time.Second
	// statesEvery is the cadence of the states read — the whole house, several
	// hundred kilobytes on a modest install — that feeds the sensor and update
	// surfaces. A minute, not the poll interval: every rule that ships for
	// those surfaces dwells for minutes, and reading the house four times a
	// minute against a Raspberry Pi buys nothing anyone can observe.
	statesEvery = time.Minute
	// registryEveryReads is how many states reads pass between re-reads of
	// the entity registry, which maps an entity to its integration and changes
	// about as often as somebody adds a device.
	registryEveryReads = 5
	// cursorStaleSkew is how far the persisted cursor may sit ahead of the
	// newest record Home Assistant still holds before it is treated as no
	// longer valid upstream. Small clock differences are normal; a cursor
	// minutes ahead of a NON-EMPTY listing means the position it names is gone.
	cursorStaleSkew = 5 * time.Minute
)

// healthSnapshot is what one source's verification ladder reads: the current
// log listing keyed by record identity, and each integration's config-entry
// states. Refreshed on the dwell tick, and only while something is pending.
type healthSnapshot struct {
	records map[string]logRecord
	// entries maps an integration domain to the states of its config entries.
	// A domain absent from the map has no predicate — that is rung 2, not
	// health.
	entries map[string][]string
	at      time.Time
}

// failedEntryStates are config-entry states that mean an integration is broken
// rather than merely not loaded. `not_loaded` is deliberately absent: a
// disabled integration is a choice, not an incident.
var failedEntryStates = map[string]bool{
	"setup_error":     true,
	"setup_retry":     true,
	"migration_error": true,
	"failed_unload":   true,
}

// servedSource is one SignalSource this adapter serves.
type servedSource struct {
	filter *filter
	token  string
	// cursor is the newest record timestamp already considered. Records at or
	// before it are skipped on a backfill pass so a restart does not replay the
	// whole log.
	cursor time.Time
	// cancel stops this source's session runner.
	cancel context.CancelFunc
	// key identifies the connection parameters, so a config edit that changes
	// where or as whom we connect restarts the session and nothing else does.
	key string
	// snapshot is the verification ladder's view of this instance.
	snapshot *healthSnapshot
	// unreadable is set when the latest log read failed or the session that
	// carries reads ended, and cleared by the next successful read. A snapshot
	// inside the closing part says the log was read THEN — this says whether
	// it still can be, which is what "unreadable at the close" asks.
	unreadable bool
	// standing is, per surface, the set of condition keys currently standing
	// — the dedup for STATES, as seen is for occurrences. A condition is fed to
	// consider when it enters the set and forgotten when it leaves, so its
	// next appearance is a new report. Memory only: a restart re-reports what
	// stands, and the manager's cooldown absorbs that.
	standing map[string]map[string]bool
	// pendingUpdates is the update digest's current set of entity ids; the
	// digest is re-fed when the set grows.
	pendingUpdates map[string]bool
	// registry maps entity id to the integration that owns it, for the
	// sensor surface's `integration` label.
	registry map[string]string
	// statesReads counts states reads, pacing the registry re-read.
	statesReads int
	// seen is the latest occurrence timestamp considered per record key —
	// the dedup between the two arrival paths. The cursor cannot be it: a
	// cursor is one instant for the whole source, so a second record logged
	// at the same instant as the one that advanced it would be dropped, and
	// an event racing a sweep over the same occurrence would be considered
	// twice. Per record, the same occurrence is one timestamp, and is
	// considered once whichever path brings it — which is why the sweep
	// skips only what is strictly OLDER than the cursor and lets a record AT
	// it through to this check. Pruned to the listing on every sweep.
	seen map[string]time.Time
}

type adapter struct {
	mgr  *managerclient.Manager
	name string
	// self drops records about agent-ops' own machinery before anything else
	// looks at them. See selfexclude.go for why this is an invariant rather
	// than a filter.
	self *selfExcluder

	// pending holds matched signals through their `for` window.
	pending *pendingQueue
	// inhibit suppresses consequences of an already-reported cause.
	inhibit *inhibitor
	// cap bounds signals per source per minute, reporting what it clips.
	cap *emitcap.Cap
	// clipped records the last reported clip count per source, so the
	// condition is only rewritten when it changes.
	clipped sync.Map

	mu       sync.Mutex
	sources  map[string]*servedSource
	reported map[string]string // last reported status per source (avoid spam)
	// postFailing marks sources whose last post to the manager failed, so the
	// failure is reported once and its recovery once.
	postFailing sync.Map
	// sessions holds the live Home Assistant session per source, for the
	// health snapshot refresh.
	sessions map[string]*haSession
	// poll overrides pollEvery; zero means the constant. Tests shorten it.
	poll time.Duration
	// states overrides statesEvery the same way.
	states time.Duration
}

func (a *adapter) statesInterval() time.Duration {
	if a.states > 0 {
		return a.states
	}
	return statesEvery
}

func (a *adapter) pollInterval() time.Duration {
	if a.poll > 0 {
		return a.poll
	}
	return pollEvery
}

func main() {
	name := os.Getenv("ADAPTER_NAME")
	if name == "" {
		name = "home-assistant"
	}
	a := &adapter{
		mgr:      managerclient.NewManager(env.Must("MANAGER_URL"), env.Must("ADAPTER_TOKEN")),
		name:     name,
		self:     newSelfExcluder(),
		sources:  map[string]*servedSource{},
		reported: map[string]string{},
		sessions: map[string]*haSession{},
		inhibit:  newInhibitor(),
		cap:      emitcap.New(env.Int("EMIT_PER_MINUTE", emitcap.DefaultPerMin)),
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a.pending = newPendingQueue(a.health, func(source string, sigs []managerclient.Signal) {
		a.post(ctx, source, sigs)
	})
	go a.runDwellFlusher(ctx)
	log.Printf("signal-ha adapter starting (adapter=%s)", name)

	for ctx.Err() == nil {
		a.refreshSources(ctx)
		sleep.Ctx(ctx, refreshEvery)
	}
	a.stopAll()
}

// refreshSources re-reads served sources, validates config and credentials, and
// reports changes as each source's Ready condition. An invalid source is
// dropped from the served set; the others keep flowing.
func (a *adapter) refreshSources(ctx context.Context) {
	infos, err := a.mgr.Sources(ctx, a.name)
	if err != nil {
		log.Printf("list sources: %v", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := map[string]*servedSource{}
	for _, info := range infos {
		f, err := parseConfig(info.Config)
		if err != nil {
			a.reportLocked(ctx, info.Name, "config:"+err.Error(), false, "InvalidConfig", err.Error())
			continue
		}
		// A missing credential is reported, never worked around: connecting
		// anonymously would fail on every reconnect and read as an unreachable
		// host rather than as the configuration mistake it is.
		token, err := credentialToken(info)
		if err != nil {
			a.reportLocked(ctx, info.Name, "credential:"+err.Error(), false, "MissingCredential", err.Error())
			continue
		}

		src := &servedSource{filter: f, token: token, key: f.endpoint + "\x00" + token, seen: map[string]time.Time{}}
		if prev, ok := a.sources[info.Name]; ok {
			// Config edits must not replay history, and must not reconnect
			// unless they changed where or as whom we connect.
			src.cursor = prev.cursor
			src.snapshot = prev.snapshot
			src.unreadable = prev.unreadable
			src.seen = prev.seen
			src.standing = prev.standing
			src.pendingUpdates = prev.pendingUpdates
			src.registry = prev.registry
			src.statesReads = prev.statesReads
			if prev.key == src.key {
				src.cancel = prev.cancel
			} else {
				prev.cancel()
			}
		} else {
			src.cursor = a.loadCursor(ctx, info.Name)
		}
		next[info.Name] = src
		if src.cancel == nil {
			sctx, cancel := context.WithCancel(ctx)
			src.cancel = cancel
			go a.runSession(sctx, info.Name)
		}
	}
	for name, src := range a.sources {
		if _, kept := next[name]; !kept {
			src.cancel()
			delete(a.sessions, name)
			log.Printf("stopped session for %s", name)
		}
	}
	a.sources = next
}

// credentialToken finds the long-lived access token the reconciler projected
// for this source. Secret key `token`; `TOKEN` is accepted because Secrets
// written by hand often use it.
func credentialToken(info managerclient.SourceInfo) (string, error) {
	if info.CredentialEnvPrefix == "" {
		return "", fmt.Errorf("no credentialsSecretRef on this SignalSource — set one holding a Home Assistant " +
			"long-lived access token under the key `token` (the manager reads no Secrets; the reconciler " +
			"projects it into this pod)")
	}
	for _, key := range []string{"token", "TOKEN"} {
		if v := os.Getenv(info.CredentialEnvPrefix + key); v != "" {
			return v, nil
		}
	}
	return "", fmt.Errorf("the projected credential Secret has no `token` key (expected env %stoken)",
		info.CredentialEnvPrefix)
}

// reportLocked posts a source's Ready condition when its reported state has
// changed. Caller holds a.mu.
func (a *adapter) reportLocked(ctx context.Context, source, state string, ready bool, reason, message string) {
	if a.reported[source] == state {
		return
	}
	a.reported[source] = state
	go func() { _ = a.mgr.ReportStatus(ctx, source, ready, reason, message) }()
}

func (a *adapter) report(ctx context.Context, source, state string, ready bool, reason, message string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reportLocked(ctx, source, state, ready, reason, message)
}

// loadCursor reads a source's persisted cursor. A missing or unparsable cursor
// starts at "now": a first-time source must not open conversations for every
// error already sitting in the instance's log.
func (a *adapter) loadCursor(ctx context.Context, source string) time.Time {
	raw, err := a.mgr.GetState(ctx, source, cursorKey)
	if err != nil {
		log.Printf("reading cursor for %s: %v", source, err)
		return time.Now().UTC()
	}
	if raw == "" {
		now := time.Now().UTC()
		if err := a.mgr.PutState(ctx, source, cursorKey, now.Format(time.RFC3339)); err != nil {
			log.Printf("seeding cursor for %s: %v", source, err)
		}
		return now
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		log.Printf("resetting unparsable cursor for %s: %q", source, raw)
		return time.Now().UTC()
	}
	return t.UTC()
}

// runSession keeps one source connected, reconnecting on failure.
func (a *adapter) runSession(ctx context.Context, source string) {
	for ctx.Err() == nil {
		endpoint, token, ok := a.connectionFor(source)
		if !ok {
			return
		}
		sess, err := haConnect(ctx, endpoint, token, func(eventType string, data json.RawMessage) {
			if eventType == "system_log_event" {
				a.handleEvent(ctx, source, data)
			}
		})
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("%s: %v", source, err)
				a.report(ctx, source, "connect:"+err.Error(), false, "Unreachable", err.Error())
				sleep.Ctx(ctx, connectBackoff)
			}
			continue
		}

		if err := a.startSession(ctx, source, sess); err != nil {
			if ctx.Err() == nil {
				log.Printf("%s: %v", source, err)
				a.report(ctx, source, "start:"+err.Error(), false, "Unreachable", err.Error())
			}
			sess.Close()
			sleep.Ctx(ctx, connectBackoff)
			continue
		}
		a.report(ctx, source, "ok", true, "AdapterReady", "connected to "+endpoint)
		go a.runPoller(ctx, source, sess)
		go a.runStatesLoop(ctx, source, sess)

		if !a.awaitSessionEnd(ctx, source, sess) {
			return
		}
	}
}

// awaitSessionEnd blocks until the context is cancelled or the session ends.
// Returns false when the caller should stop (shutdown); true when it should
// reconnect — having marked the source unreadable and reported the
// disconnect first.
func (a *adapter) awaitSessionEnd(ctx context.Context, source string, sess *haSession) bool {
	select {
	case <-ctx.Done():
		sess.Close()
		return false
	case <-sess.Done():
		a.mu.Lock()
		delete(a.sessions, source)
		// No session, no reads: the log stays unreadable until a
		// reconnected session's first read succeeds.
		if src, ok := a.sources[source]; ok {
			src.unreadable = true
		}
		a.mu.Unlock()
		if ctx.Err() == nil {
			err := sess.Err()
			log.Printf("%s: session ended: %v — reconnecting", source, err)
			a.report(ctx, source, "closed", false, "Disconnected",
				fmt.Sprintf("the Home Assistant connection ended (%v); reconnecting", err))
			sleep.Ctx(ctx, connectBackoff)
		}
		return true
	}
}

// startSession subscribes, learns who this token is, and backfills.
func (a *adapter) startSession(ctx context.Context, source string, sess *haSession) error {
	cctx, cancel := context.WithTimeout(ctx, haCommandTimeout)
	defer cancel()
	if err := sess.SubscribeEvents(cctx, "system_log_event"); err != nil {
		return fmt.Errorf("subscribing to system_log_event: %w", err)
	}
	// Self-exclusion mechanism 3. A failure here is NOT fatal: mechanisms 1 and
	// 2 need no read, which is the entire reason there are three.
	if user, err := sess.CurrentUser(cctx); err != nil {
		log.Printf("%s: cannot read the token's own user (%v) — self-exclusion falls back to its two "+
			"read-free mechanisms", source, err)
	} else {
		a.self.learnUser(user)
	}
	a.mu.Lock()
	a.sessions[source] = sess
	a.mu.Unlock()
	// The first sweep is the backfill. Declining it (`backfill: false`) means
	// "do not report what was logged while I was down", so the cursor is
	// moved past the listing instead — polling goes on from there.
	src := a.source(source)
	a.sweep(ctx, source, sess, src != nil && src.filter.backfill)
	return nil
}

// runPoller reads the listing on every tick for as long as the session lives.
// It is the ordinary path a record takes; the event subscription is the fast
// path an instance with `fire_event` on gets, and the cursor deduplicates the
// two. A failed read is logged by the sweep and retried on the next tick; it
// never ends the session — the ping loop owns that judgement.
func (a *adapter) runPoller(ctx context.Context, source string, sess *haSession) {
	t := time.NewTicker(a.pollInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.Done():
			return
		case <-t.C:
			a.sweep(ctx, source, sess, true)
		}
	}
}

// sweep reads the log listing once and does two things with it: stores it as
// the source's health snapshot, and — when consider is set — feeds every record
// newer than the cursor through the rule path. Home Assistant's listing is a
// deduplicated map keyed exactly as a record's initiationId is, whose entry's timestamp
// and count advance on every recurrence, so a recurring record shows up here as
// a newer one: that is what the dwell's "still recurring at the close" rung is
// fed by on an install that fires no events.
//
// It is also where a stale cursor is recovered: a position minutes AHEAD of
// everything Home Assistant still holds names a record that is gone (the log
// was cleared, or this cursor was written against another instance), and
// keeping it would silence the source forever. Re-read instead of stalling.
//
// With consider unset the cursor is moved past the listing and nothing is
// reported — the connect-time sweep of a source that declined the backfill.
func (a *adapter) sweep(ctx context.Context, source string, sess *haSession, consider bool) {
	src := a.source(source)
	if src == nil {
		return
	}
	lst, err := a.readListing(ctx, source, sess)
	if err != nil {
		log.Printf("%s: reading system_log: %v", source, err)
		return
	}
	records := lst.records
	// The two sweep-cadence surfaces ride on this read, whatever `consider`
	// says: a surface condition is a state, and declining the log backfill
	// says nothing about states.
	defer a.observeSweepSurfaces(ctx, source, sess, lst)
	newest := time.Time{}
	for i := range records {
		if at := records[i].At(); at.After(newest) {
			newest = at
		}
	}
	if !consider {
		// Everything listed counts as seen: the cursor moves past it, and the
		// records AT the new cursor are remembered so the strict gate does
		// not hand them to consider on the next sweep.
		a.mu.Lock()
		if src, ok := a.sources[source]; ok {
			for i := range records {
				if at := records[i].At(); !at.IsZero() {
					src.seen[records[i].Key()] = at
				}
			}
		}
		a.mu.Unlock()
		if !newest.IsZero() {
			a.setCursor(source, newest)
			a.persistCursor(ctx, source, newest)
		}
		return
	}
	// The cursor is written under a.mu by advance and setCursor, from the
	// event path as well as this one; read it the same way.
	a.mu.Lock()
	cursor := src.cursor
	a.mu.Unlock()
	if len(records) > 0 && !cursor.IsZero() && newest.Add(cursorStaleSkew).Before(cursor) {
		log.Printf("%s: persisted cursor %s is ahead of everything Home Assistant still holds (newest %s) — "+
			"re-reading the whole log", source, cursor.Format(time.RFC3339), newest.Format(time.RFC3339))
		cursor = time.Time{}
		a.setCursor(source, time.Time{})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].At().Before(records[j].At()) })
	for i := range records {
		// STRICTLY older than the cursor is skipped. A record AT the cursor
		// reaches consider, where the per-record timestamp memory tells the
		// occurrence that advanced the cursor from a second record logged in
		// the same instant — the cursor alone cannot. After a restart that
		// memory is empty, so the one record at the persisted cursor is
		// considered again; the manager's cooldown absorbs that.
		if at := records[i].At(); !at.IsZero() && !cursor.IsZero() && at.Before(cursor) {
			continue
		}
		a.consider(ctx, source, &records[i])
	}
	a.pruneSeen(source, records)
}

// observeSweepSurfaces feeds the config-entry and repair surfaces from the
// sweep: the entries the listing read already fetched, and the issue registry
// — one more small command, issued only while that surface is on.
func (a *adapter) observeSweepSurfaces(ctx context.Context, source string, sess *haSession, lst listing) {
	src := a.source(source)
	if src == nil {
		return
	}
	now := time.Now()
	if p := src.filter.surfaces.configEntries; p.enabled && lst.entriesRead {
		a.reconcile(ctx, source, surfaceConfigEntry, configEntryRecords(lst.entries, p.accept, now))
	}
	if p := src.filter.surfaces.repairs; p.enabled {
		cctx, cancel := context.WithTimeout(ctx, haCommandTimeout)
		issues, err := sess.Repairs(cctx)
		cancel()
		if err != nil {
			log.Printf("%s: reading repairs: %v", source, err)
		} else {
			a.reconcile(ctx, source, surfaceRepair, repairRecords(issues, p.accept, now))
		}
	}
}

// runStatesLoop reads the house on its own cadence for the sensor and update
// surfaces, for as long as the session lives. Nothing is read while both are
// off.
func (a *adapter) runStatesLoop(ctx context.Context, source string, sess *haSession) {
	a.sweepStates(ctx, source, sess)
	t := time.NewTicker(a.statesInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.Done():
			return
		case <-t.C:
			a.sweepStates(ctx, source, sess)
		}
	}
}

// sweepStates is one states read, and the registry read it paces.
func (a *adapter) sweepStates(ctx context.Context, source string, sess *haSession) {
	src := a.source(source)
	if src == nil {
		return
	}
	sp := src.filter.surfaces
	if !sp.sensors.enabled && !sp.updates.enabled {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, haCommandTimeout)
	states, err := sess.States(cctx)
	cancel()
	if err != nil {
		log.Printf("%s: reading states: %v", source, err)
		return
	}
	now := time.Now()
	if sp.sensors.enabled {
		a.mu.Lock()
		reads := src.statesReads
		src.statesReads++
		registry := src.registry
		a.mu.Unlock()
		if registry == nil || reads%registryEveryReads == 0 {
			// Its own budget: the registry is the same size as the states
			// read that preceded it, and must not inherit what that spent.
			rctx, rcancel := context.WithTimeout(ctx, haCommandTimeout)
			entries, err := sess.EntityRegistry(rctx)
			rcancel()
			if err != nil {
				log.Printf("%s: reading the entity registry: %v", source, err)
			} else {
				registry = make(map[string]string, len(entries))
				for _, e := range entries {
					registry[e.EntityID] = e.Platform
				}
				a.mu.Lock()
				src.registry = registry
				a.mu.Unlock()
			}
		}
		a.reconcile(ctx, source, surfaceSensor, sensorRecords(states, registry, sp.sensors.accept, now))
	}
	if sp.updates.enabled {
		pending := pendingUpdates(states)
		next := make(map[string]bool, len(pending))
		grew := false
		a.mu.Lock()
		for _, u := range pending {
			next[u.EntityID] = true
			if !src.pendingUpdates[u.EntityID] {
				grew = true
			}
		}
		src.pendingUpdates = next
		// The digest stands while anything is pending, so a rule that dwells
		// it is answered by the ladder like any other surface condition.
		if src.standing == nil {
			src.standing = map[string]map[string]bool{}
		}
		rec := updateDigest(pending, now)
		if len(pending) > 0 {
			src.standing[surfaceUpdate] = map[string]bool{rec.Key(): true}
		} else {
			src.standing[surfaceUpdate] = map[string]bool{}
		}
		a.mu.Unlock()
		if grew {
			a.consider(ctx, source, &rec)
		}
	}
}

// reconcile replaces one surface's standing set with what a read found,
// feeding the conditions that just appeared through consider. A condition
// still standing is not fed again; one that left is forgotten, so its next
// appearance is a new report.
func (a *adapter) reconcile(ctx context.Context, source, surface string, current map[string]logRecord) {
	a.mu.Lock()
	src, ok := a.sources[source]
	if !ok {
		a.mu.Unlock()
		return
	}
	if src.standing == nil {
		src.standing = map[string]map[string]bool{}
	}
	prev := src.standing[surface]
	next := make(map[string]bool, len(current))
	var fresh []logRecord
	for key, rec := range current {
		next[key] = true
		if !prev[key] {
			fresh = append(fresh, rec)
		}
	}
	src.standing[surface] = next
	a.mu.Unlock()
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].Key() < fresh[j].Key() })
	for i := range fresh {
		a.consider(ctx, source, &fresh[i])
	}
}

// pruneSeen forgets the dedup timestamps of records Home Assistant no longer
// lists AND that are strictly older than the cursor — the gate skips those
// anyway. A record delivered by event before the listing shows it is not yet
// listed but sits AT the cursor, and forgetting it here is exactly what would
// let the next sweep consider it a second time. Keeping every key ever seen
// would only grow; this keeps the listing plus the cursor's instant.
func (a *adapter) pruneSeen(source string, records []logRecord) {
	listed := make(map[string]bool, len(records))
	for i := range records {
		listed[records[i].Key()] = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if src, ok := a.sources[source]; ok {
		for key, at := range src.seen {
			if !listed[key] && at.Before(src.cursor) {
				delete(src.seen, key)
			}
		}
	}
}

// handleEvent turns one live system_log_event into a signal.
func (a *adapter) handleEvent(ctx context.Context, source string, data json.RawMessage) {
	var rec logRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		log.Printf("%s: undecodable system_log_event: %v", source, err)
		return
	}
	a.consider(ctx, source, &rec)
}

// consider runs one record through exclusion, scope, rules, inhibition and the
// dwell queue, posting whatever survives immediately.
func (a *adapter) consider(ctx context.Context, source string, rec *logRecord) {
	// Self-exclusion runs FIRST — before matching, before the cursor. A record
	// about agent-ops' own machinery must not reach the filters at all: no rule
	// may re-admit it, and it must not advance a cursor as though it had been
	// considered.
	if excluded, _ := a.self.Excludes(rec); excluded {
		return
	}

	a.mu.Lock()
	src, ok := a.sources[source]
	if !ok {
		a.mu.Unlock()
		return
	}
	// One occurrence, one consideration, whichever path brought it: a record
	// whose timestamp has not moved since it was last considered is the same
	// occurrence again — the poll re-listing what an event delivered, or an
	// event for what a sweep just fed in. A record with no timestamp cannot
	// be told apart from its last occurrence, so it is never deduplicated.
	if at := rec.At(); !at.IsZero() {
		if last, dup := src.seen[rec.Key()]; dup && !at.After(last) {
			a.mu.Unlock()
			return
		}
		src.seen[rec.Key()] = at
	}
	f := src.filter
	a.mu.Unlock()

	if !f.Matches(rec) {
		return
	}
	sig := normalize(source, rec)
	rule, hasRule := f.Rule(&sig)
	// The cursor is the LOG's read position. A surface record carries the
	// time it was first seen, and moving the cursor to that would skip log
	// records HA lists a moment later with an earlier timestamp.
	advance := func() {
		if rec.Surface == "" {
			a.advance(ctx, source, rec.At())
		}
	}
	if hasRule && rule.drop {
		advance()
		return
	}

	// Inhibition before the dwell queue: a consequence of an already reported
	// cause must not even occupy a window.
	a.inhibit.Observe(source, f.rules, &sig)
	if a.inhibit.Inhibited(source, f.rules, &sig) {
		advance()
		return
	}

	// The cursor advances for a deferred signal too. A restart inside a window
	// loses at most that window, and a problem real enough to survive
	// verification is still logging — so it is re-detected. Holding the cursor
	// back instead would replay the whole window on every restart.
	if hasRule && rule.dwell > 0 {
		a.pending.Add(source, sig, rule, rec.Count)
		advance()
		return
	}
	if a.post(ctx, source, []managerclient.Signal{sig}) {
		advance()
	}
}

// advance moves and persists a source's cursor.
//
// Post-then-persist: a crash between the two re-posts the same initiationIds,
// which the manager's cooldown absorbs. Losing a record would be the worse
// failure, so the ordering is deliberate.
func (a *adapter) advance(ctx context.Context, source string, at time.Time) {
	if at.IsZero() {
		return
	}
	a.mu.Lock()
	src, ok := a.sources[source]
	if !ok || !at.After(src.cursor) {
		a.mu.Unlock()
		return
	}
	src.cursor = at
	a.mu.Unlock()
	a.persistCursor(ctx, source, at)
}

func (a *adapter) persistCursor(ctx context.Context, source string, at time.Time) {
	if err := a.mgr.PutState(ctx, source, cursorKey, at.UTC().Format(time.RFC3339)); err != nil && ctx.Err() == nil {
		log.Printf("persisting cursor for %s: %v", source, err)
	}
}

func (a *adapter) setCursor(source string, at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if src, ok := a.sources[source]; ok {
		src.cursor = at
	}
}

func (a *adapter) source(name string) *servedSource {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sources[name]
}

func (a *adapter) connectionFor(source string) (endpoint, token string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	src, found := a.sources[source]
	if !found {
		return "", "", false
	}
	return src.filter.endpoint, src.token, true
}

// post sends signals through the emit cap and reports clipping. It is the
// single exit from this adapter: both the immediate path and the dwell queue go
// through it, so the cap cannot be bypassed by one of them.
//
// More than maxBatchPerSrc signals — a dwell flush deciding many integrations
// at once — go out as several batches, never cut to the first: a signal past
// the batch size would otherwise vanish with nothing reporting it, where the
// cap reports every signal it clips. It reports true only if every batch was
// handed over.
func (a *adapter) post(ctx context.Context, source string, sigs []managerclient.Signal) bool {
	if len(sigs) == 0 {
		return false
	}
	posted := true
	for len(sigs) > 0 {
		n := min(len(sigs), maxBatchPerSrc)
		posted = a.postBatch(ctx, source, sigs[:n]) && posted
		sigs = sigs[n:]
	}
	return posted
}

// postBatch sends one batch of at most maxBatchPerSrc signals — the size the
// payload clamp's per-signal share is computed for.
func (a *adapter) postBatch(ctx context.Context, source string, sigs []managerclient.Signal) bool {
	n, clipped := a.cap.Allow(source, len(sigs))
	if n == 0 {
		a.reportClipping(ctx, source, clipped)
		return false
	}
	allowed := clampBatch(sigs[:n])
	if _, err := a.mgr.Inbound(ctx, source, allowed); err != nil {
		if ctx.Err() == nil {
			log.Printf("posting %d signals for %s: %v", len(allowed), source, err)
			// The clip first, the lost post LAST: both write the same Ready
			// condition, and the one that stands must be the graver fact.
			a.reportClipping(ctx, source, clipped)
			a.reportPostFailure(ctx, source, err)
		}
		return false
	}
	// Recovery FIRST, the clip AFTER: a window still clipping re-asserts
	// EmitCapReached on top of the recovered condition rather than under it.
	a.reportPostRecovered(ctx, source)
	a.reportClipping(ctx, source, clipped)
	log.Printf("posted %d log signal(s) for %s", len(allowed), source)
	return true
}

// reportPostFailure surfaces a rejected or unreachable manager on the source's
// Ready condition. A signal this adapter could not hand over is otherwise a
// silent drop behind a process that looks healthy — the one outcome the
// contract forbids — and the emission is not replayable: the event stream
// has moved on. So the loss is REPORTED, once per outage, where an operator
// reads conditions; the next successful post clears it.
func (a *adapter) reportPostFailure(ctx context.Context, source string, err error) {
	if _, failing := a.postFailing.LoadOrStore(source, true); failing {
		return
	}
	msg := "signals could not be handed to the manager and were lost: " + err.Error()
	// Synchronous, so the failure and its recovery are ordered as they happened.
	_ = a.mgr.ReportStatus(ctx, source, false, "PostFailed", msg)
}

// reportPostRecovered clears a reported post failure on the first success.
func (a *adapter) reportPostRecovered(ctx context.Context, source string) {
	if _, failing := a.postFailing.LoadAndDelete(source); !failing {
		return
	}
	_ = a.mgr.ReportStatus(ctx, source, true, "AdapterReady", "posting to the manager again")
}

// reportClipping surfaces a clipped window on the source's condition. Silent
// clipping is how an incident goes missing, so it is reported the first time
// the count changes and never merely logged.
func (a *adapter) reportClipping(ctx context.Context, source string, clipped int) {
	if clipped == 0 {
		return
	}
	if prev, ok := a.clipped.Load(source); ok && prev.(int) == clipped {
		return
	}
	a.clipped.Store(source, clipped)
	msg := fmt.Sprintf("emit cap reached: %d signal(s) clipped in the last minute — "+
		"something is logging far faster than an agent can act on it", clipped)
	log.Printf("%s: %s", source, msg)
	// Synchronous: post() orders this AFTER a recovery report on purpose.
	_ = a.mgr.ReportStatus(ctx, source, false, "EmitCapReached", msg)
}

// runDwellFlusher refreshes each source's health view and decides pending
// entries whose window has closed.
func (a *adapter) runDwellFlusher(ctx context.Context) {
	for ctx.Err() == nil {
		a.refreshSnapshots(ctx)
		a.pending.Flush(time.Now())
		sleep.Ctx(ctx, dwellTick)
	}
}

// refreshSnapshots re-reads the health view for every connected source that has
// something pending. Nothing pending means nothing to verify, so a quiet
// install issues no commands at all.
func (a *adapter) refreshSnapshots(ctx context.Context) {
	a.mu.Lock()
	sessions := map[string]*haSession{}
	for name, sess := range a.sessions {
		sessions[name] = sess
	}
	a.mu.Unlock()
	if !a.pending.HasEntries() {
		return
	}
	for name, sess := range sessions {
		a.refreshSnapshot(ctx, name, sess)
	}
}

// refreshSnapshot re-reads the health view for one source, for the dwell
// flusher. The records it read are not considered here — that is the sweep's
// job on its own cadence — so a pending entry is verified against a listing at
// most one dwell tick old without the poll interval having to match it.
func (a *adapter) refreshSnapshot(ctx context.Context, source string, sess *haSession) {
	if _, err := a.readListing(ctx, source, sess); err != nil {
		log.Printf("%s: reading system_log for verification: %v", source, err)
	}
}

// readListing reads the current log listing and config-entry states, stores
// them as the source's health snapshot, and returns the records for the caller
// to consider. ONE read serves both jobs: a snapshot older than the record
// just considered could not see the recurrence that was just fed in.
//
// A failed read leaves the previous snapshot in place rather than clearing it,
// and marks the source unreadable instead: the snapshot still records what
// was last observed, the mark says the log cannot be observed now, and the
// ladder's rung 3 reads both.
func (a *adapter) readListing(ctx context.Context, source string, sess *haSession) (listing, error) {
	cctx, cancel := context.WithTimeout(ctx, haCommandTimeout)
	defer cancel()
	records, err := sess.SystemLog(cctx)
	if err != nil {
		a.mu.Lock()
		if src, ok := a.sources[source]; ok {
			src.unreadable = true
		}
		a.mu.Unlock()
		return listing{}, err
	}
	snap := &healthSnapshot{
		records: make(map[string]logRecord, len(records)),
		entries: map[string][]string{},
		at:      time.Now(),
	}
	for _, r := range records {
		snap.records[r.Key()] = r
	}
	out := listing{records: records}
	// config_entries/get serves two readers: the config-entry surface, and
	// the dwell ladder's first rung for LOG records. With the surface off it
	// is issued only while a dwell is pending — an install with nothing
	// pending and the surface off issues it never. An ADMIN command: a
	// read-only token simply gets no predicate, which is rung 2 — not an
	// error worth reporting on the source.
	wantEntries := a.pending.HasEntriesFor(source)
	if src := a.source(source); src != nil && src.filter.surfaces.configEntries.enabled {
		wantEntries = true
	}
	if wantEntries {
		// Its own budget: it must not inherit what the listing read spent.
		ectx, ecancel := context.WithTimeout(ctx, haCommandTimeout)
		entries, err := sess.ConfigEntries(ectx)
		ecancel()
		if err == nil {
			out.entries, out.entriesRead = entries, true
			for _, e := range entries {
				snap.entries[e.Domain] = append(snap.entries[e.Domain], e.State)
			}
		}
	}
	a.mu.Lock()
	if src, ok := a.sources[source]; ok {
		src.snapshot = snap
		src.unreadable = false
	}
	a.mu.Unlock()
	return out, nil
}

// listing is one read of the log listing and the config entries beside it.
// entriesRead is false when the entries command failed — a non-admin token —
// so the config-entry surface does not mistake "could not read" for "all
// loaded".
type listing struct {
	records     []logRecord
	entries     []configEntry
	entriesRead bool
}

// health is the adapter's verification ladder over one source's snapshot.
//
//	rung 1  the integration has config entries -> is any of them still failing?
//	rung 2  no predicate -> was the record STILL occurring as the window closed?
//	rung 3  the log is unreadable at the close -> pending.Unreadable
//
// Rung 3 is checked FIRST and is distinct from rung 2's "no predicate": rung 2
// judges recurrence from a log that was read through the close, rung 3 has no
// such read to judge from. The log is unreadable when any of these holds:
//
//   - no snapshot was ever taken
//   - the snapshot is stale: taken before the window's closing part began. The
//     flusher refreshes every dwellTick while anything is pending, so a healthy
//     session always lands one inside that part
//   - the latest read failed, or the session ended (servedSource.unreadable).
//     A snapshot inside the closing part proves the log was read then, not
//     that it still can be — without this, an instance lost late in a long
//     window would be judged quiet for up to a third of the dwell
//
// A source no longer served is none of these. It was withdrawn, not lost, so
// its conditions are gone: the adapter posts nothing for a source it does not
// serve.
//
// Only integrations with config entries carry a predicate. Core loggers (and
// YAML-configured integrations, which have no entries) fall to rung 2
// deliberately: recurrence is what the log itself can prove, and inventing a
// health check for the rest would mean guessing. Recurrence early in the window
// that then stopped is a blip that healed, not a problem still live — which is
// what `since` is for.
//
// `since` is the start of the window's closing part. A count that rose during
// the window is the log saying it kept happening — but a count that rose in the
// first thirty seconds and never again is a blip that healed, and the record's
// own timestamp (its latest occurrence) is what tells the two apart.
func (a *adapter) health(ref recordRef, since time.Time) pending.Verdict {
	view, ok := a.healthViewOf(ref)
	if !ok {
		return pending.Gone
	}
	// A surface condition's own truth is whether it still stands on the
	// latest read of its surface: an entry still failing, an issue still
	// filed, a sensor still faulting. Cleared before the close is churn. A
	// surface never read cannot say, and that is rung 3 — emit, fail open.
	if view.isSurface {
		return view.surfaceVerdict()
	}
	if view.snap == nil || view.snap.at.Before(since) || view.unreadable {
		return pending.Unreadable
	}
	return recordVerdict(view.snap, ref, since)
}

// healthView is what health reads of a source under the adapter's lock, so the
// verdict itself is computed without holding it.
type healthView struct {
	snap        *healthSnapshot
	unreadable  bool
	isSurface   bool
	surfaceRead bool
	standing    bool
}

// healthViewOf copies ref's source state under the lock. The bool is false
// when the source is no longer served.
func (a *adapter) healthViewOf(ref recordRef) (healthView, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	src, ok := a.sources[ref.source]
	if !ok {
		return healthView{}, false
	}
	view := healthView{snap: src.snapshot, unreadable: src.unreadable}
	if surface := surfaceOfName(ref.logger); surface != "" {
		view.isSurface = true
		set, read := src.standing[surface]
		view.surfaceRead = read
		view.standing = set[ref.logger+"@"+ref.location]
	}
	return view, true
}

// surfaceVerdict judges a surface condition from its surface's latest read.
func (v healthView) surfaceVerdict() pending.Verdict {
	switch {
	case !v.surfaceRead:
		return pending.Unreadable
	case v.standing:
		return pending.Unhealthy
	}
	return pending.Healthy
}

// anyEntryFailed reports whether any of an integration's config entries is in a
// state that means it is broken.
func anyEntryFailed(states []string) bool {
	for _, st := range states {
		if failedEntryStates[st] {
			return true
		}
	}
	return false
}

// recordVerdict is rungs 1 and 2 over a readable snapshot.
func recordVerdict(snap *healthSnapshot, ref recordRef, since time.Time) pending.Verdict {
	states, hasPredicate := snap.entries[ref.integration]
	if anyEntryFailed(states) {
		return pending.Unhealthy
	}

	rec, present := snap.records[ref.logger+"@"+ref.location]
	switch {
	case present && rec.Count > ref.countAtOpen && !rec.At().Before(since):
		// It was still happening as the window closed. That is the strongest
		// evidence the log can give, and it outranks a loaded config entry: an
		// integration can be up and failing at the same time. A count that rose
		// only BEFORE `since` falls through: it recurred, and then it stopped.
		return pending.Unhealthy
	case present && hasPredicate:
		// Every entry loaded and no new occurrences: it recovered.
		return pending.Healthy
	case present:
		return pending.Unknown
	case hasPredicate:
		// The record is gone from the listing — the log was cleared or Home
		// Assistant restarted — and the integration is loaded.
		return pending.Gone
	default:
		return pending.Unknown
	}
}

func (a *adapter) stopAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for name, src := range a.sources {
		src.cancel()
		delete(a.sources, name)
	}
	for name, sess := range a.sessions {
		sess.Close()
		delete(a.sessions, name)
	}
}
