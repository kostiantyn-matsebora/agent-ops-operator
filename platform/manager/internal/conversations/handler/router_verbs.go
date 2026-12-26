package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// ReleaseRuntime deletes a conversation's runtime pod and NOTHING else — the
// conversation, its threads, its inputs, its run history and its context handle
// all survive, and the next input admits it again with a fresh pod.
//
// This is eviction, reached by hand. Automatic eviction only runs when something
// is WAITING for capacity; with nothing waiting, an idle pod holds its slot, its
// checkout and whatever its runtime keeps resident until the idle TTL expires —
// and the installs that raise that TTL (large repositories, local models worth
// keeping warm) are exactly the ones where the wait is longest.
//
// The pod is deleted directly rather than flagged for the reconciler. Immediacy
// is the whole feature, and a field whose only purpose is to defer the thing
// being asked for would be state standing in for an action.
func (r *Router) ReleaseRuntime(ctx context.Context, conv *state.ConversationRecord) error {
	// The SAME predicate that makes a pod evictable, called rather than
	// restated — see inputqueue.NeedsWorker. The two refusals below differ because
	// the reasons differ: one is dangerous, the other merely pointless.
	if conv.Inflight != nil {
		// Refused, not honored. Deleting a pod mid-run is doubly harmful: the
		// replacement is created immediately (Inflight makes NeedsWorker true) but
		// /work hands it nothing, so it idles out its TTL — the LONG one — and is
		// reaped as Succeeded, which clears Inflight, which makes the input
		// pending again and RE-RUNS work that may already have acted. /close
		// already owns abandonment, and owns it safely.
		r.FanOutSend(ctx, conv, channelscontract.Warn(fmt.Sprintf(
			"⚠️ Not released — run `%s` is still in progress, and releasing the runtime "+
				"now would stall it and then repeat it. Wait for it to finish, or use "+
				"`/close` to abandon the run and end the conversation.",
			conv.Inflight.RunID)))
		return nil
	}
	if inputqueue.NeedsWorker(conv, inputqueue.Queued(ctx, r.Inputs, conv.Name)) {
		r.FanOutSend(ctx, conv, channelscontract.Warn(
			"⚠️ Not released — there is still queued work, so the runtime would be "+
				"recreated immediately and nothing would be freed. Try again once the "+
				"agent has caught up."))
		return nil
	}
	var pod corev1.Pod
	name := types.NamespacedName{Namespace: r.Namespaces.Conversations, Name: kernel.PodName(conv.Name)}
	if err := r.Client.Get(ctx, name, &pod); err != nil {
		if !apierrors.IsNotFound(err) {
			return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
		}
		// The desired state already holds. Not an error, and worth saying: the
		// difference between "released it" and "there was nothing running" is the
		// difference between a command that worked and one that was ignored.
		r.FanOutSend(ctx, conv, channelscontract.Notice(
			"💤 Nothing to release — this conversation has no runtime running. "+
				"It stays open; the next message starts one."))
		return nil
	}
	if err := client.IgnoreNotFound(r.Client.Delete(ctx, &pod)); err != nil {
		return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	r.FanOutSend(ctx, conv, channelscontract.Notice(r.releaseText(ctx, conv)))
	return nil
}

// releaseText says what the release COST. Continuity is not a guess: the
// manager already computes whether this conversation's runtime can carry context
// across a pod loss, and the dispatch path uses the same answer to decide
// whether to hand back a context handle at all.
//
// Where it cannot, the warning is not announcing a new loss — the idle TTL would
// have caused exactly the same one — but a release somebody CHOSE should state
// its price while they are choosing it, rather than leaving it to be discovered
// as a fault later.
func (r *Router) releaseText(ctx context.Context, conv *state.ConversationRecord) string {
	const kept = "♻️ Runtime released — the slot is free. This conversation and its thread " +
		"stay open, and it keeps its context: the next message picks up where this left off."
	const fresh = "♻️ Runtime released — the slot is free. This conversation and its thread " +
		"stay open, but this runtime does not keep context between runs, so the next " +
		"message starts fresh."
	// The profile is NOT read here any more: it is no longer an input to what
	// executes a conversation, and reading one to answer this would be the
	// habit this change ended.
	backend, err := r.Peers.Backend(ctx, conv.ID)
	if err != nil {
		// Degrade to the neutral wording rather than failing: the pod is already
		// gone, and refusing to report a completed release because a Get failed
		// would be the worst of both outcomes.
		return neutralRelease
	}
	if backend.ContinuityPossible {
		return kept
	}
	return fresh
}

const neutralRelease = "♻️ Runtime released — the slot is free. This conversation and its " +
	"thread stay open; send a message to continue."

// CloseConversation says goodbye on every bound thread and closes the
// Conversation — /close, the console batch and the manager's timer all arrive
// here, which is what keeps the farewell, the teardown and the capacity release
// from drifting between originators.
//
// No authorization check: no surface in this system authorizes individual
// senders, and inventing one here would be the only such check in it.
func (r *Router) CloseConversation(ctx context.Context, conv *state.ConversationRecord) error {
	text := "👋 Conversation closed. This thread is archived — reply here and I " +
		"will start a fresh conversation, or reopen this one from the console to " +
		"continue with its history."
	if conv.Inflight != nil {
		// Honored mid-run on purpose: /close is most wanted for an agent that
		// has gone off the rails, and refusing then would make it useless.
		text = "👋 Conversation closed while a run was in progress — " +
			conv.Inflight.RunID + " was abandoned. This thread is archived, " +
			"and the conversation can be reopened from the console."
	}
	return r.closeConversation(ctx, conv, text)
}

// AutoCloseConversation is the timer's entry point. It differs from a manual
// close in WORDS ONLY — a conversation ended by a timer needs the farewell more
// than one ended by hand, and it has to name the window so the person reading it
// can find the setting responsible.
func (r *Router) AutoCloseConversation(ctx context.Context, conv *state.ConversationRecord, idleFor time.Duration) error {
	return r.closeConversation(ctx, conv, fmt.Sprintf(
		"👋 Closed automatically after %s with no activity. This thread is "+
			"archived and nothing was lost — the conversation and its answers are "+
			"still readable, and it can be reopened from the console to continue "+
			"with its history.", idleFor.Round(time.Minute)))
}

// closeConversation is the ONE implementation. Its final step is a STATUS
// WRITE, not a delete: a closed conversation is inert but intact, so its
// recorded runs, its context handle and its volume state all survive and it can
// be reopened. Deletion is a second verb with its own flag and its own clock,
// measured from the ClosedAt stamped here.
//
// The teardown that used to ride on deletion — runtime pod, MCP ConfigMap,
// close-topic ops, capacity — is the reconciler's, driven off the phase. Doing
// it here as well would be a second implementation of it.
//
// RECURSIVELY closes every LIVE conversation this one directly caused, through
// the SAME `cascadeCloseMembers` helper the coordinator's own MCP `close` verb
// already uses (coordinate.go) — so `/close`, the console's bulk close (a
// fan-out of `/close`) and the idle timer all reach a root's members exactly as
// that verb does, with no reason required or threaded through: a plain human
// close carries none, which `cascadeCloseMembers` already allows.
//
// THE CASCADE RUNS EVEN WHEN THIS CONVERSATION IS ALREADY CLOSED — only the
// farewell and the status write are skipped then. A cascade that fails
// partway (a transient API error on some descendant) leaves THIS conversation
// already persisted Closed, so a retry that short-circuited on "already
// closed" would never reach the un-cascaded members again: the root would
// read Closed forever while a child sat open beneath it. Falling through
// unconditionally is what `coordinate.go`'s `closeWithCascade` already does
// for the same reason — its own self-close step no-ops the same way on an
// already-closed conversation, and the cascade call after it is never gated
// on that.
func (r *Router) closeConversation(ctx context.Context, conv *state.ConversationRecord, farewell string) error {
	// LEAVES FIRST: the members close before this conversation does, so a
	// cascade that fails part way leaves an OPEN, still-reachable root over a
	// partly closed subtree (a retry resumes), never a Closed root over open
	// members nothing can reach. Same order as closeWithCascade.
	if err := r.cascadeCloseMembers(ctx, conv.ID, ""); err != nil {
		return err
	}
	if conv.Phase != state.PhaseClosed {
		// A STABLE op id, so a close whose status write fails and is retried says
		// goodbye once rather than once per attempt. The farewell still goes
		// FIRST: a thread that simply stops is indistinguishable from a fault,
		// so a lost farewell is worse than a suppressed duplicate.
		r.eachBoundThread(ctx, conv, "", func(ch *agentopsv1alpha1.Channel, tid *string) {
			r.Ops.EnqueueFarewell(ctx, ch, conv, tid, channelscontract.Notice(farewell))
		})
		now := time.Now()
		if err := state.IgnoreNotFound(state.Patch(ctx, r.Conversations, conv, func(rec *state.ConversationRecord) {
			rec.Phase = state.PhaseClosed
			rec.ClosedAt = &now
		})); err != nil {
			return err
		}
		log.FromContext(ctx).Info("conversation closed", "conversation", conv.Name)
	}
	// A run on the still-open root may have invoked a member after the walk
	// listed; a closed root can invoke nothing more, so this sweep is the last
	// word and finds only stragglers.
	return r.cascadeCloseMembers(ctx, conv.ID, "")
}

// DeleteTree deletes a conversation and its whole causedBy subtree, LEAVES
// FIRST and the conversation itself last, so a deletion that fails part way
// never leaves a member whose parent is gone. The subtree is listed fresh at
// run time, never trusted from accept time: a member still open is closed
// before it goes, and a member created after the first listing is caught by
// re-listing until nothing is left under the conversation.
func (r *Router) DeleteTree(ctx context.Context, name string) error {
	rootID, err := r.liveRootID(ctx, name)
	if err != nil {
		return err
	}
	for pass := 0; pass < deleteTreePasses; pass++ {
		empty, passErr := r.deleteSubtreePass(ctx, rootID, name)
		if passErr != nil {
			return passErr
		}
		if empty {
			break
		}
	}
	// Last look before the root goes: a straggler left means a retry, never an orphan.
	left, err := r.Descendants(ctx, rootID)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return fmt.Errorf("conversation %s still has %d member(s) after deletion; retrying", name, len(left))
	}
	return r.deleteRecord(ctx, name)
}

// deleteTreePasses bounds how many times DeleteTree re-lists the subtree for a
// member created while it was deleting.
const deleteTreePasses = 5

// liveRootID resolves the root's own ID ONCE: a retry re-reads it fresh, so a
// root deleted (ID gone) and recreated under the same Name mid-retry walks the
// NEW life's subtree, never the old one's orphaned descendants
// (conversation-identity Decision 6). Not found yields "", which
// Descendants/CascadeOrder treat as "no subtree" rather than an error.
func (r *Router) liveRootID(ctx context.Context, name string) (string, error) {
	root, _, err := r.Conversations.Get(ctx, state.Key(name))
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return root.ID, nil
}

// deleteSubtreePass lists the subtree under rootID and deletes every member,
// leaves first. It reports whether the subtree was already empty.
func (r *Router) deleteSubtreePass(ctx context.Context, rootID, name string) (empty bool, err error) {
	descendants, err := r.Descendants(ctx, rootID)
	if err != nil {
		return false, err
	}
	if len(descendants) == 0 {
		return true, nil
	}
	byName := make(map[string]*state.ConversationRecord, len(descendants))
	for i := range descendants {
		byName[descendants[i].Name] = &descendants[i]
	}
	for _, n := range conversationtask.CascadeOrder(rootID, name, descendants) {
		m, ok := byName[n]
		if !ok {
			continue // the root itself, deleted last
		}
		if err := r.deleteMember(ctx, m); err != nil {
			return false, err
		}
	}
	return false, nil
}

// deleteMember closes a member still open, then deletes its record.
func (r *Router) deleteMember(ctx context.Context, m *state.ConversationRecord) error {
	if m.Phase != state.PhaseClosed {
		if err := r.closeConversationReason(ctx, m, "the root conversation was deleted"); err != nil {
			return err
		}
	}
	return r.deleteRecord(ctx, m.Name)
}

// deleteRecord deletes one conversation record, a record already gone being
// the outcome asked for.
func (r *Router) deleteRecord(ctx context.Context, name string) error {
	if err := r.Conversations.Delete(ctx, state.Key(name)); err != nil && !errors.Is(err, state.ErrNotFound) {
		return err
	}
	return nil
}

// ReopenConversation brings a closed conversation back to Idle.
//
// The materialized refs are left EXACTLY as they are. That is the whole design:
// refs are snapshots and their CONTENT is re-read at every use, so a reopen that
// "re-resolved" wiring would do the one thing the snapshot rule forbids — let a
// Pipeline edit re-wire a conversation that already exists. A reopened
// conversation is the SAME conversation with the same profile and the same
// capabilities, or it is a new conversation wearing an old name.
//
// Continuity is restored where it was PROMISED: under contextStorage: volume the
// workspace and the context handle are both still there, so the agent resumes;
// under none it answers fresh and says so, exactly as a resume already does.
//
// Threads are re-established by the reconciler's ordinary ensure-topic pass,
// which carries the archived thread id as a hint (see TopicDescriptor).
func (r *Router) ReopenConversation(ctx context.Context, conv *state.ConversationRecord) error {
	if conv.Phase != state.PhaseClosed {
		return fmt.Errorf("conversation %s is not closed", conv.Name)
	}
	if !conv.Live() {
		// A deletion-marked record is already on its way out under a
		// finalizer (design conversation-identity, Decision 5) — reopening
		// it would fight the delete that is still in flight rather than
		// resolve to "not found" the way a genuinely absent name does.
		return fmt.Errorf("conversation %s: %w", conv.Name, state.ErrNotFound)
	}
	if err := r.refuseReopenBehindOpenSuccessor(ctx, conv); err != nil {
		return err
	}
	if err := r.validateRefs(ctx, conv); err != nil {
		return err
	}
	now := time.Now()
	return state.Patch(ctx, r.Conversations, conv, func(rec *state.ConversationRecord) {
		rec.Phase = state.PhaseIdle
		rec.ClosedAt = nil
		rec.Reopens++
		rec.LastActivity = &now
	})
}

// refuseReopenBehindOpenSuccessor is the ONE verb that could break equality
// routing's at-most-one-open invariant (conversation-provenance: "Reopen
// SHALL be refused while another open conversation carries the same
// correlationId for that pipeline, with a reason naming the successor") —
// reopening conv while a `-N` successor with the same correlationId is
// already open would let two conversations answer for one correlation id.
//
// A conversation carrying no correlationId (legacy, or never
// signal-originated) has nothing to collide on and is never refused.
func (r *Router) refuseReopenBehindOpenSuccessor(ctx context.Context, conv *state.ConversationRecord) error {
	if conv.CorrelationID == "" {
		return nil
	}
	list, err := r.Conversations.List(ctx, state.ByCorrelationID, conv.CorrelationID)
	if err != nil {
		return err
	}
	for i := range list {
		successor := &list[i]
		if successor.Name == conv.Name || successor.Phase == state.PhaseClosed {
			continue
		}
		if !conv.SameOrigin(successor) {
			continue
		}
		return fmt.Errorf("cannot reopen %s: %s already carries the same correlationId and is open",
			conv.Name, successor.Name)
	}
	return nil
}
