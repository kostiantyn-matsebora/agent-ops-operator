package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// processWorkDone is /work/done's domain logic: resolve the conversation by
// ID, record the run and its inputs, judge the turn, manage the phase, fan the
// reply out and route a member result. The registered handler calls it; the
// binding owns the HTTP shape.
func (s *Work) processWorkDone(ctx context.Context, d contract.WorkDone) error {
	conv, err := s.workDoneConversation(ctx, d.Convo)
	if err != nil {
		return err
	}
	key := state.Key(conv.Name)
	rep := &workDoneRun{d: &d, now: time.Now().UTC()}
	// An unavailable context during an OUTAGE holds its work instead of losing
	// it: the input stays pending so it can be dispatched once contexts are
	// reachable again, with the context it was always meant to continue.
	// Consuming it here would spend the message on a failure the infrastructure
	// caused.
	if d.Continuity == contract.ContinuityUnavailable {
		rep.hold = s.breaker().Report()
	}
	if recErr := s.recordReport(ctx, &conv, key, rep); recErr != nil {
		return recErr
	}
	if settleErr := s.settleQueuedRun(ctx, rep); settleErr != nil {
		return settleErr
	}
	outcome, err := s.applyWorkDone(ctx, key, rep)
	if err != nil {
		return err
	}
	conv = outcome.conv
	// Phase moves in its OWN write, never folded into the one above: a run that
	// was still in flight when /close landed reports its completion here, and
	// this write must not un-close the conversation when that belated report
	// lands — Closed is sticky until an explicit reopen. Folded in, a write
	// landing after close's own silently reverted phase to Idle/Queued while
	// leaving ClosedAt stamped — measured live on the chart-v14.0.0 release
	// smoke (TestConsoleLifecycle/close_then_delete).
	if phaseErr := s.setPhaseUnlessClosed(ctx, conv.Name, outcome.desiredPhase); phaseErr != nil {
		return phaseErr
	}
	s.emitRunCompleted(ctx, &conv, &d, rep.ev.latencyMs)
	s.deliverRun(ctx, &conv, key, d.RunID, rep.result)
	if outcome.maxTurnsExceeded {
		s.escalateOnMaxTurns(ctx, &conv)
	}
	return nil
}

// workDoneConversation resolves the conversation a report is for.
//
// The report's Convo is the runtime's own CONVO_ID, echoed back verbatim from
// the value GET /work handed it — resolved the same way, by ID, never by a
// Name a deleted-and-recreated conversation could share with the one this
// report is actually for (conversation-identity Decision 1/7).
func (s *Work) workDoneConversation(ctx context.Context, id string) (state.ConversationRecord, error) {
	conv, _, err := s.conversationByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return conv, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
	}
	return conv, err
}

// workDoneRun is one /work/done report as it moves through processing: the
// report itself, what it was judged to be and what it consumed.
type workDoneRun struct {
	d   *contract.WorkDone
	now time.Time
	// hold keeps the run's inputs pending because contexts are unreachable.
	hold bool
	// missed is a Coordinator root's turn that failed to move.
	missed bool
	// result is the report's answer, cut to maxRecordedResult.
	result string
	ev     inflightEvidence
}

// recordReport reads the inflight evidence, judges a Coordinator root's turn
// and appends the run to the conversation's history.
func (s *Work) recordReport(ctx context.Context, conv *state.ConversationRecord, key state.Key, rep *workDoneRun) error {
	rep.ev = s.readInflight(ctx, conv, rep)
	rep.result = rep.d.Result
	if len(rep.result) > maxRecordedResult {
		rep.result = rep.result[:maxRecordedResult]
	}
	// A Coordinator root's turn is judged BEFORE the run is recorded and its
	// inflight entry cleared (design D-B, moveperturn.go). That order is what
	// makes the hand-back durable: a manager that stops between the append and
	// the record below leaves the inflight entry in place, so the runtime's
	// retried report is judged again and the append, idempotent per run, lands
	// once. The corrective input is pending, so the phase lands Queued. A run
	// that reaches maxTurns is not judged: the root closes on that edge, and a
	// hand-back into a thread about to close helps nobody.
	if !turnsReachMax(conv) && s.Router != nil {
		rep.missed = s.actOnMiss(ctx, conv, rep.d.RunID, rep.result, judgeRootTurn(conv, rep.d.Status, rep.ev.turn, rep.ev.recorded))
	}
	if err := s.recordRun(ctx, key, newRun(rep)); err != nil {
		return err
	}
	if rep.d.Continuity == contract.ContinuityContinued {
		s.breaker().Continued()
	}
	return nil
}

// escalateOnMaxTurns escalates a Coordinator root that reached its maxTurns.
//
// Budget edges are evaluated PER COORDINATOR LEVEL (design D-E): only a
// conversation that is itself a Coordinator's root carries a Budget, and only
// ITS OWN maxTurns bounds ITS OWN turns.
//
// async-command-bus task 5.4: this lands AFTER recordRun — so enqueuing it as
// a "conv" task (when s.Transport is set) never races the run being recorded.
// A retried /work/done redelivery re-enters this same path, recordRun's own
// de-duplication already makes THAT idempotent, and the close task is submitted
// under a CommandID stable per conversation, so a redelivery resubmits the SAME
// suppressed id rather than a second one.
func (s *Work) escalateOnMaxTurns(ctx context.Context, conv *state.ConversationRecord) {
	digest := fmt.Sprintf("budget-exceeded: maxTurns (%d) reached", conv.Budget.MaxTurns)
	if err := s.escalateBudgetExceeded(ctx, conv, digest); err != nil {
		log.FromContext(ctx).Info("escalating on maxTurns",
			"conversation", conv.Name, "error", err.Error())
	}
}

// inflightEvidence is what a work report consumed, read off the inflight entry
// BEFORE it is cleared.
type inflightEvidence struct {
	recorded []state.RecordedInput
	// queued is the run's claim on the input queue and items the inputs it
	// consumed, both read off the inflight entry before it is cleared. Empty for
	// a run dispatched from a legacy record input.
	queued    *state.InflightRun
	items     []state.InputItem
	startedAt *time.Time
	latencyMs int64
	turn      turnEvidence
}

// readInflight reads what this run consumed and when it started — the only
// place this run's true start time is ever recorded. A coordinator's member is
// created mid-run, well before the run that invoked it writes its own entry;
// the console anchors the member's transcript position to this run's window
// (item #15 QA) and needs a real StartedAt for it, not the finish time
// standing in for both ends.
//
// The messages this run consumed are recorded WITH the run: the record must
// exist before the reconciler is allowed to prune the queue entry, or a
// crash between the two would lose what a person said, silently.
//
// The move stamp (design D-A) is consumed with the rest of the inflight
// entry — read here, judged later, surviving nowhere else.
func (s *Work) readInflight(ctx context.Context, conv *state.ConversationRecord, rep *workDoneRun) inflightEvidence {
	var ev inflightEvidence
	inf := conv.Inflight
	if inf == nil || inf.RunID != rep.d.RunID {
		return ev
	}
	ev.latencyMs = rep.now.Sub(inf.DispatchedAt).Milliseconds()
	started := inf.DispatchedAt
	ev.startedAt = &started
	if inf.TaskUID != "" {
		claim := *inf
		ev.queued = &claim
		ev.items = s.readQueuedItems(ctx, inf.TaskUID)
	}
	if !rep.hold {
		// A legacy run (no task) consumed inputs of the record: the record's own
		// list is where an earlier release's run left them.
		legacy := conv.LegacyRunInputs(inf.InputIDs) //nolint:staticcheck // a legacy run names its inputs here, read only for the one release
		ev.recorded = append(s.recordItems(ctx, legacy), s.recordItems(ctx, ev.items)...)
	}
	ev.turn = turnEvidence{Dispatched: !rep.hold && rep.d.Continuity != contract.ContinuityUnavailable, Moved: inf.Moved}
	return ev
}

// newRun builds the run entry a work report records.
func newRun(rep *workDoneRun) state.Run {
	d := rep.d
	finished := rep.now
	return state.Run{
		RunID: d.RunID, Status: d.Status, ExitCode: d.ExitCode, Result: rep.result,
		StartedAt: rep.ev.startedAt, FinishedAt: &finished,
		// This manager owes the reply to every bound thread. Recorded on the run
		// itself so the obligation survives the process that took it on.
		DeliveryTracked: true,
		// The questions, beside the answer. Without them a conversation records
		// half a thread: durable results linked by inputIds to text the queue
		// already deleted.
		Inputs: rep.ev.recorded,
	}
}

// workDoneOutcome is what folding a report into the conversation decided.
type workDoneOutcome struct {
	conv             state.ConversationRecord
	desiredPhase     string
	maxTurnsExceeded bool
}

// applyWorkDone folds the report into the conversation record: consumed
// inputs, cleared inflight entry, reported context, turn count and the phase
// the conversation should settle in.
func (s *Work) applyWorkDone(ctx context.Context, key state.Key, rep *workDoneRun) (workDoneOutcome, error) {
	var out workDoneOutcome
	reported := rep.d.RuntimeContextID
	if reported == "" {
		reported = rep.d.SessionID // the retired spelling, accepted for one release
	}
	queued := s.hasQueuedInputs(ctx, string(key))
	updated, err := state.Mutate(ctx, s.Conversations, key, func(c *state.ConversationRecord) error {
		consumeInflight(c, rep, reported)
		out.maxTurnsExceeded = countTurn(c)
		out.desiredPhase = state.PhaseIdle
		if rep.missed || queued {
			out.desiredPhase = state.PhaseQueued
		}
		c.LastActivity = &rep.now
		return nil
	})
	if err != nil {
		return workDoneOutcome{}, err
	}
	out.conv = updated
	return out, nil
}

// hasQueuedInputs reports whether the conversation has an input waiting on the
// queue. A read that fails counts as yes (inputqueue.Queued): the phase is only a
// label, and Queued is the one that does no harm to a conversation with work.
func (s *Work) hasQueuedInputs(ctx context.Context, name string) bool {
	return inputqueue.Queued(ctx, s.Inputs, name) > 0
}

// consumeInflight marks the run's inputs processed, clears its inflight entry
// and applies the report's context to the record.
func consumeInflight(c *state.ConversationRecord, rep *workDoneRun, reported string) {
	if inf := c.Inflight; inf != nil && inf.RunID == rep.d.RunID && !rep.hold {
		c.MarkLegacyRunProcessed()
	}
	if c.Inflight != nil && c.Inflight.RunID == rep.d.RunID {
		c.Inflight = nil
	}
	if rep.hold {
		recordHeldReport(c, rep.d, reported)
		return
	}
	applyReport(c, rep.d, reported)
}

// recordHeldReport applies a work report the manager HELD, rewording the
// continuity condition. Only a report that CLAIMS the context was lost is
// reworded: one making no claim leaves an earlier condition exactly as it was.
func recordHeldReport(c *state.ConversationRecord, d *contract.WorkDone, reported string) {
	applyReport(c, d, reported)
	if d.Continuity == contract.ContinuityUnavailable {
		holdContinuity(c)
	}
}

// countTurn counts a turn on the conversation WHOSE OWN status this is, when
// ITS OWN run is recorded — never when a member's result arrives as an input,
// so N members finishing at once is one turn (design D-C, D-E). Absent Budget
// means this conversation is not itself a Coordinator's root: nothing to
// count. Reports whether maxTurns is now reached.
func countTurn(c *state.ConversationRecord) bool {
	b := c.Budget
	if b == nil {
		return false
	}
	b.Turns++
	return b.MaxTurns > 0 && b.Turns >= b.MaxTurns
}

// emitRunCompleted records the run's completion on the activity feed.
func (s *Work) emitRunCompleted(ctx context.Context, conv *state.ConversationRecord, d *contract.WorkDone, latencyMs int64) {
	pipeline := s.pipelineName(ctx, conv)
	s.emitRunCalls(ctx, conv, pipeline, d.RunID, d)
	runEvent := activity.Event{
		Kind:     activity.KindRunCompleted,
		From:     activity.Node(activity.NodeRuntime, s.runtimeName(ctx, conv)),
		To:       s.originNode(pipeline, conv.Name),
		Pipeline: pipeline, Conversation: conv.Name, RunID: d.RunID,
		LatencyMs: latencyMs, Detail: d.Status,
	}
	if d.Status != "succeeded" {
		runEvent.Status = activity.StatusError
	}
	if d.ExitCode != nil {
		runEvent.Detail = fmt.Sprintf("%s (exit %d)", d.Status, *d.ExitCode)
	}
	s.Activity.Emit(runEvent)
}

// deliverRun is the FAST PATH of reply delivery: the operator delivers, and
// agent output goes to EVERY bound thread through the serving adapters. This is
// the only delivery path — agents never post to a transport themselves, so no
// runtime holds channel credentials and no surface can mistake silence for
// success.
//
// It is not the only path: the reply's op id is stable per conversation x
// channel x run and delivery is marked on the run, so a manager restart in the
// window between the run's write and an adapter claiming the op re-derives the
// answer from reconciliation instead of losing it. The message is composed from
// the RECORDED run so both paths say the same thing.
func (s *Work) deliverRun(ctx context.Context, conv *state.ConversationRecord, key state.Key, runID, result string) {
	if s.Router == nil {
		return
	}
	if len(conv.ChannelRefs) > 0 {
		s.Router.FanOutThread(ctx, conv)
	}
	if conv.CausedBy != nil {
		s.routeMemberResult(ctx, conv, key, runID, result)
	}
}

// routeMemberResult turns a member's result into an input on its PARENT, one
// hop (coordination-loop) — the FAST PATH. The reconciler backstop re-derives a
// missed append from `causedBy and !RoutedToParent`.
func (s *Work) routeMemberResult(ctx context.Context, conv *state.ConversationRecord, key state.Key, runID, result string) {
	// Keyed on conv.ID, not conv.Name (conversation-identity Decision 6):
	// a member deleted and recreated under the same name while its
	// parent is still open must never have its first run's result
	// skipped as a dup of its predecessor's.
	dedup := "member:" + conv.ID + ":" + runID
	if err := s.Router.AppendMemberResult(ctx, conv, dedup, result); err != nil {
		log.FromContext(ctx).Info("routing member result to parent (backstop will retry)",
			"conversation", conv.Name, "parentId", conv.CausedBy.Parent, "error", err.Error())
		return
	}
	if err := s.Runs.Grow(ctx, key, runID, state.Run{RoutedToParent: true}); err != nil && !errors.Is(err, state.ErrNotFound) {
		log.FromContext(ctx).Info("marking run routed to parent (backstop will retry)",
			"conversation", conv.Name, "runId", runID, "error", err.Error())
	}
}

// maxRecordedResult bounds the result kept on a run; a longer one is cut, never
// refused.
const maxRecordedResult = 2000

// turnsReachMax reports whether recording one more turn reaches the root's
// maxTurns, judged on the record read before the write.
func turnsReachMax(c *state.ConversationRecord) bool {
	b := c.Budget
	return b != nil && b.MaxTurns > 0 && b.Turns+1 >= b.MaxTurns
}

// recordRun appends the run unless the history already holds it: a retried
// report whose first attempt landed the run but not the inflight clear must not
// record it twice.
func (s *Work) recordRun(ctx context.Context, key state.Key, run state.Run) error {
	runs, err := s.Runs.List(ctx, key)
	if err != nil {
		return err
	}
	for i := range runs {
		if runs[i].RunID == run.RunID {
			return nil
		}
	}
	return s.Runs.Append(ctx, key, run)
}

// applyReport records what a work report says about the context onto the
// conversation: the handle, the brief and the continuity condition.
func applyReport(c *state.ConversationRecord, d *contract.WorkDone, reported string) {
	// LATEST-WINS, and recorded on a FAILED run too.
	//
	// This was write-once, which was unsound: a run may legitimately end in a
	// different context than it was asked to continue, and keeping the first
	// handle then named something that no longer existed. Because dispatch and
	// ingest both key off it, every later message repeated the same failed
	// continuation — one recoverable loss became permanent. Recording on failure
	// matters for the same reason: a crash after the context was established
	// otherwise strands it, and the next message starts over.
	if reported != "" {
		c.SetContextID(reported)
	}
	// LATEST-WINS, same rule as the context handle: the agent restates what the
	// conversation is about having read the whole context, so a report omitting
	// it leaves the stored one untouched rather than blanking it.
	if d.Brief != "" {
		brief := d.Brief
		if len(brief) > agentopsv1alpha1.MaxBrief {
			brief = brief[:agentopsv1alpha1.MaxBrief]
		}
		c.Brief = brief
	}
	// Context continuity, recorded where anyone can see it. This is the one
	// failure that leaves a conversation looking entirely healthy — same phase,
	// same run history, answers still arriving — while every answer is given
	// without memory. Every other health fact about a conversation is a
	// condition, so this is one too.
	//
	// ABSENT report = no claim: a runtime that does not implement it leaves the
	// condition untouched rather than appearing to have lost something.
	switch d.Continuity {
	case contract.ContinuityUnavailable:
		reason := d.ContinuityReason
		if reason == "" {
			reason = "the runtime could not reach the context it was given"
		}
		c.SetCondition(state.Condition{
			Type: ConditionContextContinuity, Status: state.ConditionFalse,
			Reason: "ContextUnavailable", Message: reason,
		})
	case contract.ContinuityContinued:
		c.SetCondition(state.Condition{
			Type: ConditionContextContinuity, Status: state.ConditionTrue,
			Reason: "Continued", Message: "the run continued this conversation's context",
		})
	}
}

// holdContinuity rewrites an Unavailable continuity condition for a report the
// manager HELD: not this conversation's loss — contexts are unreachable across
// the install, so the work waits rather than being written off.
func holdContinuity(c *state.ConversationRecord) {
	cond := c.FindCondition(ConditionContextContinuity)
	if cond == nil || cond.Status != state.ConditionFalse {
		return
	}
	c.SetCondition(state.Condition{
		Type: ConditionContextContinuity, Status: state.ConditionFalse,
		Reason: "ContextStoreUnavailable",
		Message: "held: contexts are unreachable across this install, so this " +
			"message waits rather than being answered without its history — " + cond.Message,
	})
}

// setPhaseUnlessClosed moves a conversation to Queued or Idle after a run
// completes, UNLESS a concurrent /close already moved it to Closed — Closed
// is sticky until an explicit reopen, so a work report that was merely slow
// to arrive must never resurrect the phase close already retired.
//
// Phase is the one field here that must be re-decided against the LATEST state
// rather than the state this request started with, so the decision is made
// inside the compare-and-swap loop and a loser re-reads.
func (s *Work) setPhaseUnlessClosed(ctx context.Context, name string, desired string) error {
	_, err := state.Mutate(ctx, s.Conversations, state.Key(name), func(c *state.ConversationRecord) error {
		if c.Phase != state.PhaseClosed {
			c.Phase = desired
		}
		return nil
	})
	if err = state.IgnoreNotFound(err); err != nil {
		return fmt.Errorf("setting phase on %q: %w", name, err)
	}
	return nil
}

// recordItems renders inputs as the record a run keeps, reading each
// out-of-line payload so the record holds the message itself.
func (s *Work) recordItems(ctx context.Context, items []state.InputItem) []state.RecordedInput {
	out := make([]state.RecordedInput, 0, len(items))
	for i := range items {
		item := &items[i]
		text, labels := item.Payload, map[string]string(nil)
		if item.PayloadRef != "" {
			if blob, err := s.Blobs.Get(ctx, item.PayloadRef); err == nil {
				text, labels = blob.Payload, blob.Labels
			}
		}
		out = append(out, item.Record(text, labels))
	}
	return out
}

// readQueuedItems reads the input a claim holds. A task already gone (a retried
// report whose first pass settled it) reads as no input: that pass recorded it.
func (s *Work) readQueuedItems(ctx context.Context, taskUID string) []state.InputItem {
	item, ok, err := s.Inputs.Read(ctx, taskUID)
	if err != nil {
		log.FromContext(ctx).Error(err, "reading the input a run consumed", "task", taskUID)
		return nil
	}
	if !ok {
		return nil
	}
	return []state.InputItem{item}
}

// settleQueuedRun ends the run's claim on the input queue, after the run is
// recorded and before the inflight entry is cleared: a crash between the two
// leaves the entry in place, so the retried report settles again and reads the
// task gone, which is already done. A held run (contexts unreachable) puts its
// input back instead, to be run once they answer, and keeps its payload.
func (s *Work) settleQueuedRun(ctx context.Context, rep *workDoneRun) error {
	claim := rep.ev.queued
	if claim == nil {
		return nil
	}
	if rep.hold {
		return s.Inputs.Hold(ctx, claim.TaskUID, claim.ClaimToken, "the context was unreachable")
	}
	if err := s.Inputs.Settle(ctx, claim.TaskUID, claim.ClaimToken); err != nil {
		return err
	}
	for i := range rep.ev.items {
		if ref := rep.ev.items[i].PayloadRef; ref != "" {
			if err := s.Blobs.Delete(ctx, ref); err != nil {
				return fmt.Errorf("release the payload of input %q: %w", rep.ev.items[i].ID, err)
			}
		}
	}
	return nil
}
