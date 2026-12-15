// Transport-neutral inbound routing shared by every channel type (external
// adapters via POST /channel/inbound, built-ins via their own surfaces):
//
//	message inside a known thread  -> reply input on that conversation
//	message in an unknown thread   -> dropped (nothing to continue)
//
// CHANNELS DO NOT ORIGINATE. A Conversation is born only from a signal routed
// against a SignalSource some Ready Pipeline claims, so who answers is
// DECLARED by that claim rather than inferred. Chat is no exception: a message
// on a channel's general surface reaches the manager as a chat signal from a
// chat source (see internal/httpapi/signals.go), through the same claim check,
// cooldown, grouping and observability as an alert or a cron job.
//
// That is why there is no adoptThread, no bare-text branch, and no
// PipelineForChannel here any more. Each was a way for a channel to start a
// conversation with nothing having claimed it for the purpose — which forced
// "whichever Ready pipeline was created first" to stand in for an answer, a
// tiebreak this package refuses to make anywhere else.
//
// Conversations are bound to a SET of channels (the originating Pipeline's
// channels): every bound channel mirrors the whole conversation — acks fan out
// to all of them, and a user message is delivered to every bound channel except
// the surface that displayed it as it was typed. That delivery is the
// reconciler's, composed from the conversation's own inputs, so it survives a
// restart of this process. Transport-specific concerns (update parsing, offsets,
// approver filtering) stay in the adapter. Outbound flows back as send ops on
// the OpQueue.
package chat

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/addressing"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namewords"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// InboundMessage is one user message, already stripped of transport framing.
type InboundMessage struct {
	// ThreadID pins the message to a conversation thread; nil = the channel's
	// general surface.
	ThreadID *string
	Text     string
	// Sender is an optional transport-side identity, recorded on the input for
	// attribution when the message is delivered to the other bound surfaces.
	Sender string
}

// Router turns inbound messages into Conversations and inputs.
type Router struct {
	Client client.Client
	Reader client.Reader
	// Conversations holds the conversations.
	Conversations state.Collection[state.ConversationRecord]
	// Runs holds their append-only run history.
	Runs state.Appended[state.ConversationRecord, state.Run]
	// Blobs holds their queued input payloads.
	Blobs state.Blobs
	// Namespaces is the control/conversations pair (split-conversation-
	// namespace). Every wiring read (Pipeline, Coordinator, AgentProfile,
	// AgentRuntime, Channel) names Namespaces.Control; the one pod read
	// (ReleaseRuntime) names Namespaces.Conversations.
	Namespaces namespace.Namespaces
	Ops        *OpQueue
	// Activity records the inbound hop. Nil is inert.
	Activity *activity.Log
	// Runtime is the bootstrap runtime config — the same value httpapi.Server
	// holds — used ONLY to answer whether a released conversation keeps its
	// context. The router builds no pods.
	Runtime runtimepod.Config
}

// HandleMessage routes one inbound message arriving on a channel. Reply-only:
// a message continues the conversation bound to its thread, or it is dropped.
//
// ThreadID is required by POST /channel/inbound — a nil one cannot reach here
// through the contract. An UNKNOWN thread is dropped rather than adopted:
// adoption was origination wearing a different name.
func (r *Router) HandleMessage(ctx context.Context, ch *agentopsv1alpha1.Channel, msg InboundMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" || msg.ThreadID == nil {
		return nil
	}
	conv, err := r.convByThread(ctx, ch, *msg.ThreadID)
	if err != nil {
		// Not "no conversation here": the store could not be read, so whether
		// there is one is unknown. Say so, so the caller retries instead of
		// being told its message was accepted.
		return fmt.Errorf("find the conversation for thread %q: %w", *msg.ThreadID, err)
	}
	if conv == nil {
		// Dropped by contract (IN-2), but never silently: a reply that goes
		// nowhere has to leave a trace, or it is indistinguishable from one
		// that worked.
		log.FromContext(ctx).Info("inbound message dropped, no conversation is bound to the thread",
			"channel", ch.Name, "thread", *msg.ThreadID)
		return nil // no conversation in this thread — nothing to continue
	}
	// A conversation must never receive its own output as an input
	// (coordination-loop): an origin channel named identically to its own
	// target conversation is the shape a self-feeding loop takes.
	if ch.Name == conv.Name {
		return ErrSelfInput
	}
	// /close ends the conversation. Intercepted BEFORE the text becomes a reply
	// input: handing it to the agent would both dispatch a work unit for a
	// command and leave the conversation open.
	if isCloseCommand(text) {
		return r.CloseConversation(ctx, conv)
	}
	// A CLOSED conversation is inert, so an input appended here would sit
	// forever and never dispatch — a silent black hole on a surface where
	// somebody is waiting for an answer. Say so instead, and create nothing:
	// the same shape every command whose whole result is a reply already takes.
	//
	// Deliberately NOT an implicit reopen: reopening re-materialises threads on
	// every bound channel, which is a decision, not something a stray "thanks"
	// in an archived topic should trigger.
	if conv.Phase == state.PhaseClosed {
		r.Ops.EnqueueMessage(ctx, ch, conv, msg.ThreadID, ClosedConversationNotice())
		return nil
	}
	// /exit releases the runtime and keeps the conversation. Intercepted for the
	// same reason /close is — the command must not become an input — but placed
	// AFTER the closed check on purpose: a closed conversation's pod is already
	// gone, so answering "nothing to release" would be technically true and
	// useless. Everything typed into a closed thread gets one answer.
	if isExitCommand(text) {
		return r.ReleaseRuntime(ctx, conv)
	}
	return r.appendReplyInput(ctx, ch, conv, text, msg.Sender)
}

// appendReplyInput queues text as an ordinary reply input on conv, attributed
// to ch and sender, then fans it out and acks every bound channel. The one
// tail a channel-inbound reply (HandleMessage) and an addressed reply signal
// (HandleAddressedReply) share, once self-input, a Closed target and any
// typed command have already been ruled out — so the two lanes can never
// drift apart on what an ordinary reply DOES, only on how its conversation
// was found.
func (r *Router) appendReplyInput(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, text, sender string) error {
	busy := conv.Inflight != nil || len(conv.Inputs) > 0
	inputID := newInputID()
	if err := r.appendInput(ctx, conv, state.InputItem{
		ID: inputID, Type: state.InputReply, Payload: text, ReceivedAt: time.Now(),
		// Channel origin, with the sender kept: this input is delivered to every
		// OTHER bound surface as an attributed relay, and reconciliation composes
		// that from the conversation alone. Sending it from here instead would be
		// a second delivery path — in memory, lost on a restart, and unable to
		// reach a surface that renders nothing it is not sent.
		Origin: &state.InputOrigin{
			Kind: state.OriginChannel, Name: ch.Name, Sender: sender,
		},
	}); err != nil {
		return err
	}
	pipeline := ""
	if p := PipelineForConversation(ctx, r.Reader, r.Namespaces.Control, conv); p != nil {
		pipeline = p.Name
	}
	// From the CHANNEL, not its adapter: a reply travels surface -> conversation,
	// and naming the channel is what lets a graph light the wiring edge it
	// actually crossed. The adapter's own hop is its op completion.
	r.Activity.Emit(activity.Event{
		Kind:         activity.KindChannelInbound,
		From:         activity.Node(activity.NodeChannel, ch.Name),
		To:           activity.Node(activity.NodeConversation, conv.Name),
		Conversation: conv.Name, Pipeline: pipeline, InputID: inputID,
		Detail: "reply on " + ch.Name,
	})
	// FAST PATH for delivery, before the ack: the reconciler re-derives this on
	// its next pass and the op ids are stable, so calling it here costs nothing
	// and buys the ORDER a thread reads in — somebody's message, then the ack
	// that answers it. Composed by the one implementation both callers share.
	if fresh, err := r.conversation(ctx, conv.Name); err == nil {
		r.FanOutThread(ctx, fresh)
	}
	ack := "🔧 On it…"
	if busy {
		ack = "⏳ Noted — I'll pick this up as soon as the current step finishes."
	}
	r.FanOutSend(ctx, conv, Notice(ack))
	return nil
}

// ReplyOutcome reports what HandleAddressedReply did, for the signal lane's
// own Signal bookkeeping (signals.go's recordReplySignal) — the
// channel-inbound lane stores no Signal and never needs to tell the two
// outcomes apart.
type ReplyOutcome int

const (
	// ReplyAppended means the text became an ordinary reply input.
	ReplyAppended ReplyOutcome = iota
	// ReplyCommandPerformed means a typed /close or /exit was interpreted
	// and performed instead. It opens and continues nothing, so nothing was
	// queued — mirroring answerCommands' own in-place-answered commands on
	// a general surface.
	ReplyCommandPerformed
)

// HandleAddressedReply is the reply-signal lane's counterpart of
// HandleMessage (design D-i/D-j of channel-output-only). ch and conv are
// ALREADY resolved — conv by its own id, ch by the agentops.dev/channel
// label — and self-input, a Closed target and the channel binding have
// already been ruled out by the caller (httpapi's resolveReply), in the
// order signal-adapter-contract's own validation table states; a bound
// thread's message proves the same three a different way, through
// convByThread and the checks above.
//
// What is left is exactly what a bound-thread message already goes
// through: a typed /close or /exit is interpreted before anything becomes
// an input, and otherwise the text is an ordinary reply with its busy-ack.
func (r *Router) HandleAddressedReply(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, text, sender string) (ReplyOutcome, error) {
	text = strings.TrimSpace(text)
	if isCloseCommand(text) {
		return ReplyCommandPerformed, r.CloseConversation(ctx, conv)
	}
	if isExitCommand(text) {
		return ReplyCommandPerformed, r.ReleaseRuntime(ctx, conv)
	}
	return ReplyAppended, r.appendReplyInput(ctx, ch, conv, text, sender)
}

// ListCommand is the name the Pipeline listing parses to.
//
// It lists PIPELINES, so it is named for them. The old name, `/agents`, was
// wrong twice over: an "agent" in this project is a DEFINITION inside a
// profile's repository, and the listing has never contained one. Publishing
// that word into a transport's own command menu — which is what the vocabulary
// now does — would carve the wrong noun into every install's composer.
const ListCommand = "pipelines"

// RetiredListCommand is the former name. It keeps WORKING, because it is
// published in installs already and a dead command is a poor way to learn about
// a rename — but nothing offers it, registers it or prints it, so nobody learns
// it from us again.
const RetiredListCommand = "agents"

// CloseCommand is the name /close parses to — a "pipeline" that ends a
// conversation rather than starting one.
const CloseCommand = "close"

// isCloseCommand recognises /close and its bot-suffixed form (/close@SomeBot).
// Deliberately strict about trailing text: "/close the incident once you have
// filed it" is an instruction for the agent, not a command for the manager.
func isCloseCommand(text string) bool {
	cmd, ok := addressing.Parse(text)
	return ok && cmd.Pipeline == CloseCommand && cmd.Rest == ""
}

// ExitCommand is the name /exit parses to — a "pipeline" that releases a
// conversation's runtime rather than starting one.
//
// One word from /close and a world away from it: /exit frees the pod and leaves
// the conversation open, /close ends the conversation and archives its thread.
// That is why both are named in the Pipeline listing and in every reply either
// one produces.
const ExitCommand = "exit"

// isExitCommand recognises /exit and its bot-suffixed form, with the same
// strictness as /close: "/exit the maintenance window once the rollout drains"
// is an instruction for the agent.
func isExitCommand(text string) bool {
	cmd, ok := addressing.Parse(text)
	return ok && cmd.Pipeline == ExitCommand && cmd.Rest == ""
}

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
	// restated — see dispatch.NeedsWorker. The two refusals below differ because
	// the reasons differ: one is dangerous, the other merely pointless.
	if conv.Inflight != nil {
		// Refused, not honored. Deleting a pod mid-run is doubly harmful: the
		// replacement is created immediately (Inflight makes NeedsWorker true) but
		// /work hands it nothing, so it idles out its TTL — the LONG one — and is
		// reaped as Succeeded, which clears Inflight, which makes the input
		// pending again and RE-RUNS work that may already have acted. /close
		// already owns abandonment, and owns it safely.
		r.FanOutSend(ctx, conv, Warn(fmt.Sprintf(
			"⚠️ Not released — run `%s` is still in progress, and releasing the runtime "+
				"now would stall it and then repeat it. Wait for it to finish, or use "+
				"`/close` to abandon the run and end the conversation.",
			conv.Inflight.RunID)))
		return nil
	}
	if dispatch.NeedsWorker(conv) {
		r.FanOutSend(ctx, conv, Warn(
			"⚠️ Not released — there is still queued work, so the runtime would be "+
				"recreated immediately and nothing would be freed. Try again once the "+
				"agent has caught up."))
		return nil
	}
	var pod corev1.Pod
	name := types.NamespacedName{Namespace: r.Namespaces.Conversations, Name: runtimepod.PodName(conv.Name)}
	if err := r.Client.Get(ctx, name, &pod); err != nil {
		if !apierrors.IsNotFound(err) {
			return err
		}
		// The desired state already holds. Not an error, and worth saying: the
		// difference between "released it" and "there was nothing running" is the
		// difference between a command that worked and one that was ignored.
		r.FanOutSend(ctx, conv, Notice(
			"💤 Nothing to release — this conversation has no runtime running. "+
				"It stays open; the next message starts one."))
		return nil
	}
	if err := client.IgnoreNotFound(r.Client.Delete(ctx, &pod)); err != nil {
		return err
	}
	r.FanOutSend(ctx, conv, Notice(r.releaseText(ctx, conv)))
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
	resolved, err := runtimepod.ResolveFor(ctx, r.Reader, r.Conversations, r.Namespaces.Control, conv, r.Runtime)
	if err != nil {
		// Degrade to the neutral wording rather than failing: the pod is already
		// gone, and refusing to report a completed release because a Get failed
		// would be the worst of both outcomes.
		return neutralRelease
	}
	if resolved.ContinuityPossible() {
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
			r.Ops.EnqueueFarewell(ctx, ch, conv, tid, Notice(farewell))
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
	// The root's own ID, resolved ONCE: a retry re-reads it fresh, so a root
	// deleted (ID gone) and recreated under the same Name mid-retry walks the
	// NEW life's subtree, never the old one's orphaned descendants
	// (conversation-identity Decision 6). Not found: rootID stays "", and
	// Descendants/CascadeOrder treat that as "no subtree" rather than an error.
	root, _, err := r.Conversations.Get(ctx, state.Key(name))
	rootID := ""
	if err == nil {
		rootID = root.ID
	} else if !errors.Is(err, state.ErrNotFound) {
		return err
	}
	for pass := 0; pass < 5; pass++ {
		descendants, err := r.Descendants(ctx, rootID)
		if err != nil {
			return err
		}
		if len(descendants) == 0 {
			break
		}
		byName := make(map[string]*state.ConversationRecord, len(descendants))
		for i := range descendants {
			byName[descendants[i].Name] = &descendants[i]
		}
		for _, n := range convtask.CascadeOrder(rootID, name, descendants) {
			m, ok := byName[n]
			if !ok {
				continue // the root itself, deleted last
			}
			if m.Phase != state.PhaseClosed {
				if err := r.closeConversationReason(ctx, m, "the root conversation was deleted"); err != nil {
					return err
				}
			}
			if err := r.Conversations.Delete(ctx, state.Key(n)); err != nil && !errors.Is(err, state.ErrNotFound) {
				return err
			}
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

// validateRefs fails a reopen that would produce a conversation which cannot
// dispatch, NAMING the missing object. Never partially reopen and never
// silently drop a binding: a conversation reopened without its profile is one
// that looks alive and answers nothing.
func (r *Router) validateRefs(ctx context.Context, conv *state.ConversationRecord) error {
	if conv.ProfileRef == "" {
		return fmt.Errorf("conversation %s names no profile", conv.Name)
	}
	var profile agentopsv1alpha1.AgentProfile
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: conv.ProfileRef}, &profile); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("cannot reopen %s: AgentProfile %q no longer exists", conv.Name, conv.ProfileRef)
		}
		return err
	}
	for _, ref := range conv.ChannelRefs {
		var ch agentopsv1alpha1.Channel
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &ch); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("cannot reopen %s: Channel %q no longer exists", conv.Name, ref)
			}
			return err
		}
	}
	return nil
}

// boundChannels resolves the channel set a new conversation binds to, with the
// originating channel guaranteed included (it is where the user is looking).
//
// Both kinds' BoundChannelRefs is now their own `spec.channelRefs`
// (coordinator-unconditional-channels), so an addressed Pipeline OR
// Coordinator conversation binds its WHOLE declared channel set, plus the
// addressing channel when that is not already one of them.
func (r *Router) boundChannels(origin Claimant, ch *agentopsv1alpha1.Channel) []state.Ref {
	if origin == nil {
		return []state.Ref{ch.Name}
	}
	refs := append([]state.Ref{}, origin.BoundChannelRefs()...)
	for _, ref := range refs {
		if ref == ch.Name {
			return refs
		}
	}
	return append(refs, ch.Name)
}

// handleListPipelines answers `/pipelines`. They are what a message
// addresses, and what carries the capabilities the resulting conversation
// will have — listing profiles would name things a user cannot actually
// address.
func (r *Router) handleListPipelines(ctx context.Context, ch *agentopsv1alpha1.Channel) error {
	entries := r.readyPipelines(ctx)
	if entries == nil {
		return fmt.Errorf("list pipelines for %s listing", ListCommand)
	}
	// Each entry carries its answering PROFILE, matching what a surface with
	// input assistance offers in its typeahead. Two Pipelines on one surface
	// is now an ordinary configuration — a source is shareable — and a bare
	// list of names is not enough to choose between them.
	lines := make([]string, 0, len(entries))
	choices := make([]Choice, 0, len(entries))
	for _, e := range entries {
		line := "• `/" + e.Name + "`"
		if e.Profile != "" {
			line += " — " + e.Profile
		}
		lines = append(lines, line)
		choices = append(choices, Choice{Label: e.Name, Command: "/" + e.Name})
	}
	sort.Strings(lines)
	// Both thread commands are named TOGETHER, with the difference spelled
	// out. Two commands one word apart, one of which archives a thread, are
	// exactly the pair nobody should have to guess between.
	msg := Notice("🤖 **Pipelines**\n" + strings.Join(lines, "\n") +
		"\n\nUsage: `/<pipeline> <task>` — each call gets its own topic.\n" +
		"Inside a conversation's own thread: `/exit` releases its runtime and keeps " +
		"the conversation, `/close` ends the conversation and archives the thread.")
	msg.Choices = choices
	r.Ops.EnqueueMessage(ctx, ch, nil, nil, msg)
	return nil
}

// resolveClaimant looks up an addressed name as a Pipeline, then a
// Coordinator (design D-B): a name held by both is reported on the
// Coordinator's own Ready, never resolved here. A plain lookup by name, no
// claim check, no Ready check — exactly as it was before a second kind
// existed. Returns a nil Claimant, not an error, when neither exists.
func (r *Router) resolveClaimant(ctx context.Context, name string) (Claimant, error) {
	return ResolveClaimant(ctx, r.Reader, r.Namespaces.Control, name)
}

// HandleCommand answers chat input that addresses a pipeline. Called from the
// CHAT SIGNAL path, which is where origination lives — commands that only
// produce a response emit a send op and create no Conversation.
//
// sender is the transport identity that typed it, when the adapter named one.
// It is carried because an addressed command is a MESSAGE like any other: it is
// delivered to every surface that did not display it, and one with no sender
// arrives there anonymous.
//
// reader is the opaque per-channel key of the person who typed it, exactly as
// the bare chat lane carries — an addressed command is equally a person
// deliberately originating a conversation, so it is owed the same read-mark
// treatment on the thread it opens.
func (r *Router) HandleCommand(ctx context.Context, ch *agentopsv1alpha1.Channel, cmd addressing.Command, sender, messageID, reader string) error {
	if isListCommand(cmd.Pipeline) {
		return r.handleListPipelines(ctx, ch)
	}
	if cmd.Pipeline == CloseCommand {
		// /close reaches HandleCommand only from a general surface, where there
		// is no conversation to end. Answer with usage rather than "unknown
		// pipeline": typing it here is an obvious mistake, not a typo.
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, Warn("⚠️ `/close` ends a conversation — send it inside that "+
			"conversation's own thread. Nothing was closed."))
		return nil
	}
	if cmd.Pipeline == ExitCommand {
		// Same shape as /close's: there is no conversation on a general surface,
		// so there is no runtime to release. Usage, not "unknown pipeline".
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, Warn("⚠️ `/exit` releases a conversation's runtime — send it "+
			"inside that conversation's own thread. Nothing was released."))
		return nil
	}
	claimant, err := r.resolveClaimant(ctx, cmd.Pipeline)
	if err != nil {
		return err
	}
	if claimant == nil {
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, Warn(fmt.Sprintf(
			"⚠️ Unknown pipeline or coordinator **%s** — see `/%s`.", cmd.Pipeline, ListCommand)))
		return nil
	}
	if cmd.Rest == "" {
		// ASK, rather than refuse. A command menu SENDS on tap, so a bare
		// command is overwhelmingly somebody who picked the Pipeline and was
		// given nowhere to type the task — not somebody who got the form wrong.
		//
		// Linked to the command that provoked it, so the answer can be traced
		// back to the Pipeline without anything being remembered in between.
		// NAMES THE ADDRESSED FORM, and must keep doing so.
		//
		// A transport whose only linkage is "this replies to that" recovers the
		// Pipeline from THIS TEXT — Telegram hands a reply the message it
		// answers, but never that message's own reply, so the chain stops here.
		// The addressed form is the one part of this sentence an adapter is
		// entitled to read.
		ask := Warn(fmt.Sprintf("💬 Reply with the task for `/%s`.", cmd.Pipeline))
		ask.ExpectsReply = true
		ask.InReplyTo = messageID
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, ask)
		return nil
	}
	capability, err := dispatch.ResolveCapability(ctx, r.Reader, claimant)
	if err != nil {
		return fmt.Errorf("%s: resolve capability: %w", claimant.GetName(), err)
	}
	_, err = r.CreateTaskConversation(ctx, ch, cmd.Rest, sender, reader, claimant, capability)
	return err
}

// CreateTaskConversation starts a task conversation originating on a channel,
// bound to the origin claimant's channel set — a Pipeline's whole
// `channelRefs`, or (design D-D) just the addressing channel for a
// Coordinator. The origin also snapshots its tooling bindings onto the
// conversation — capabilities come from the wiring that originated it, never
// from the profile. capability is the origin's ALREADY RESOLVED capability
// (see dispatch.ResolveCapability), ignored when origin is nil.
//
// reader is the opaque per-channel key of whoever typed the addressing
// command, mirrored onto OriginReader exactly as the bare chat lane's does
// (internal/httpapi/signals.go) — empty when the adapter named none.
func (r *Router) CreateTaskConversation(ctx context.Context, ch *agentopsv1alpha1.Channel, task, sender, reader string,
	origin Claimant, capability agentopsv1alpha1.AgentCapabilitySpec) (*state.ConversationRecord, error) {
	profile := capability.ProfileName()
	// NOT cut to Telegram's own topic-name shape — see `memberTitle`'s own
	// comment: Telegram enforces its own 128-character topic-name cap at the
	// adapter, and a manager-side cut of THAT shape here was one transport's
	// limit imposed on every channel and the console's own views.
	//
	// Still bounded, by agentopsv1alpha1.MaxConversationTitle — a different
	// bound for a different reason: an addressed command's task is typed by
	// a person and stored verbatim into an etcd-permanent field otherwise.
	title := agentopsv1alpha1.BoundConversationTitle("🛠 " + strings.Join(strings.Fields(task), " "))
	if profile != "" {
		title = agentopsv1alpha1.BoundConversationTitle("🤖 " + profile + ": " + strings.Join(strings.Fields(task), " "))
	}
	// The word-chain and the actual Create are AllocateName's below —
	// readable-conversation-names: an object name is a deterministic
	// word-chain, never metadata.generateName's random suffix. The word
	// source is the addressed pipeline name, non-empty by construction for
	// every caller that reaches this function with an origin; a channel
	// name covers the case the doc comment allows (origin nil).
	nameWords := ch.Name
	if origin != nil {
		nameWords = origin.GetName()
	}
	conv := &state.ConversationRecord{
		ChannelRefs: r.boundChannels(origin, ch),
		ProfileRef:  profile,
		Title:       title,
		Inputs: []state.InputItem{{
			ID: newInputID(), Type: state.InputTask,
			Payload: task, ReceivedAt: time.Now(),
			// A command is typed on a surface, so its origin is that CHANNEL —
			// which is the one destination it is not delivered to, and the
			// sender is who it is attributed to everywhere else.
			Origin: &state.InputOrigin{
				Kind: state.OriginChannel, Name: ch.Name, Sender: sender,
			},
		}},
	}
	// The person who typed the addressing command has, by definition,
	// already seen their own request — same rule the bare chat lane
	// applies in internal/httpapi/signals.go, carried here because an
	// addressed command is the OTHER origination a chat surface owns.
	if reader != "" {
		conv.OriginReader = &state.OriginReader{Channel: ch.Name, Key: reader}
	}
	nodeKind := activity.NodePipeline
	if origin != nil {
		conv.Toolsets = dispatch.ToolsetBindingOf(capability.Toolsets)
		conv.MCPConfigs = dispatch.ToolingBindingOf(capability.MCPConfigs)
		// Same helper the signal lane calls, over the same claimant's already
		// resolved capability. An addressed command grants its wiring, and the
		// execution identity and the storage are part of that wiring, not half
		// of it.
		snap := runtimepod.SnapshotFor(ctx, r.Reader, r.Namespaces.Control, origin.GetName(), capability, r.Runtime)
		conv.RuntimeRef = snap.RuntimeRef
		conv.ServiceAccountName = snap.ServiceAccountName
		conv.ContextClaimName = snap.ContextClaimName
		conv.WorkspaceClaimName = snap.WorkspaceClaimName
		// Repositories, agentFile and workingDir are resolved and snapshotted
		// here too (multi-repo-workspace design D2) — an addressed command
		// grants its wiring in full, and the workspace layout is part of that
		// wiring exactly as the claims above it are.
		repos := dispatch.ResolveRepositories(ctx, r.Reader, r.Namespaces.Control, capability)
		conv.Repositories = dispatch.RepositoriesOf(repos.Repositories)
		conv.AgentFile = dispatch.AgentFileOf(repos.AgentFile)
		conv.WorkingDir = repos.WorkingDir
		conv.TurnLimit = capability.MaxTurnsPerRun
		// Provenance, written once at creation like the bindings above it and
		// read for the same reasons they are not: attribution and reuse
		// scoping, never to resolve wiring. An addressed command is the one
		// origination that names its claimant outright, so this ref is exact
		// rather than inferred. Exactly one of the two is ever set (design
		// D-B): a Coordinator also snapshots its OWN declared channels as
		// EscalationChannelRefs — already bound into ChannelRefs above via
		// BoundChannelRefs (coordinator-unconditional-channels), this is kept
		// as separate provenance of the Coordinator's own declared set.
		if origin.ClaimantKind() == ClaimantCoordinator {
			nodeKind = activity.NodeCoordinator
			conv.CoordinatorRef = origin.GetName()
			conv.EscalationChannelRefs = origin.EscalationChannelRefs()
		} else {
			conv.PipelineRef = origin.GetName()
		}
		// A Coordinator-rooted conversation's own resource ceiling (design D-E)
		// is status, which a record carries beside the spec, so it rides the
		// one Create.
		conv.Budget = origin.SnapshotBudget()
	}
	if _, err := namewords.AllocateName(ctx, r.Conversations, "task", namewords.Words(nameWords), conv); err != nil {
		return conv, err
	}
	originName, originKind := ch.Name, activity.NodeChannel
	pipeline := ""
	if origin != nil {
		originName, originKind, pipeline = origin.GetName(), nodeKind, origin.GetName()
	}
	r.Activity.Emit(activity.Event{
		Kind:         activity.KindConversationCreated,
		From:         activity.Node(originKind, originName),
		To:           activity.Node(activity.NodeConversation, conv.Name),
		Conversation: conv.Name, Pipeline: pipeline,
		InputID: conv.Inputs[0].ID, Detail: title,
	})
	return conv, nil
}

// ClosedConversationNotice is the fixed reply a message into a Closed
// conversation's thread gets — read-only, no state change, which is what
// lets httpapi's accept step (async-command-bus design D-9) answer it
// immediately, with no task, exactly as HandleMessage's own closed branch
// does when it reaches the same state on a race.
func ClosedConversationNotice() Message {
	return Notice("This conversation is closed, so nothing here reaches the agent. " +
		"Reopen it from the console to continue with its history.")
}

// ConversationByThread is convByThread's public entry: the thread-to-
// conversation lookup an async accept step (design D-9 step 6) needs BEFORE
// enqueuing, to learn the task's own Key and to make the cheap refusals
// (self-input, a closed thread) immediate rather than deferred.
func (r *Router) ConversationByThread(ctx context.Context, ch *agentopsv1alpha1.Channel, threadID string) (*state.ConversationRecord, error) {
	return r.convByThread(ctx, ch, threadID)
}

// ConversationByID resolves a conversation by its own identity — a plain
// lookup, no claim check and no Ready check (design D-i of
// channel-output-only): an addressed reply signal finds its conversation the
// same way addressing a Pipeline or Coordinator by name already does.
// state.ErrNotFound means none exists.
func (r *Router) ConversationByID(ctx context.Context, id string) (*state.ConversationRecord, error) {
	return r.conversationByID(ctx, id)
}

// convByThread resolves a (channel, thread) pair to its conversation. Thread
// ids are opaque strings scoped per channel — no cross-channel collisions.
func (r *Router) convByThread(ctx context.Context, ch *agentopsv1alpha1.Channel, threadID string) (*state.ConversationRecord, error) {
	list, err := r.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return nil, err
	}
	for i := range list {
		c := &list[i]
		bound := c.ThreadFor(ch.Name)
		if bound == nil || *bound != threadID {
			continue
		}
		if len(c.ChannelRefs) == 0 || c.BoundTo(ch.Name) {
			return c, nil
		}
	}
	return nil, nil
}

// FanOutSend posts ONE SEMANTIC MESSAGE to every bound channel of a
// conversation, each in its own thread (channels without a binding yet are
// skipped — their topic catches up via reconciliation).
//
// Each adapter renders it independently, so the same answer may look different
// on Telegram and on the web. That is the point of fanning out meaning rather
// than markup.
func (r *Router) FanOutSend(ctx context.Context, conv *state.ConversationRecord, msg Message) {
	r.eachBoundThread(ctx, conv, "", func(ch *agentopsv1alpha1.Channel, tid *string) {
		r.Ops.EnqueueMessage(ctx, ch, conv, tid, msg)
	})
}

// FanOutThread enqueues every thread entry the conversation owes, in the order
// they happened, by reading the record's runs and calling the one function
// every producer shares (FanOutThread). Both fast paths use it — an input just
// appended, a run just recorded — and the reconciler calls the same function
// as the backstop, so the second caller is a no-op. A run list that cannot be
// read delivers the entries that need none; the reconcile re-derives the rest.
func (r *Router) FanOutThread(ctx context.Context, conv *state.ConversationRecord) map[string]bool {
	runs, _ := r.Runs.List(ctx, state.Key(conv.Name))
	return FanOutThread(ctx, r.env(), r.Ops, conv, runs)
}

// SettleDeliveredNote clears a thread's undelivered-reply note when it names
// the run that is recorded delivered there. markDelivered writes the run marker
// and then the note as two writes, and a crash between them leaves the note
// naming a reply that did arrive; both delivery passes (the fan-out and the
// reconciler backstop) call this for a run they skip as delivered. A note
// naming a DIFFERENT run is left alone: that reply is genuinely owed. Best
// effort: the note is observable bookkeeping, never what decides whether a
// reply is owed.
func SettleDeliveredNote(ctx context.Context, conversations state.Collection[state.ConversationRecord], conv *state.ConversationRecord, channel, runID string) {
	if b := conv.Thread(channel); b == nil || b.UndeliveredReply != runID {
		return
	}
	_ = clearUndeliveredNote(ctx, conversations, state.Key(conv.Name), channel, runID)
}

// eachBoundThread runs fn for every bound channel that already has a thread,
// optionally skipping one by name. Channels with no binding are skipped rather
// than queued: a send to a thread that does not exist has nowhere to land.
func (r *Router) eachBoundThread(ctx context.Context, conv *state.ConversationRecord,
	skip string, fn func(ch *agentopsv1alpha1.Channel, threadID *string)) {

	for _, ref := range conv.ChannelRefs {
		if ref == skip {
			continue
		}
		tid := conv.ThreadFor(ref)
		if tid == nil {
			continue
		}
		var bound agentopsv1alpha1.Channel
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &bound); err != nil {
			continue
		}
		fn(&bound, tid)
	}
}

// conversation re-reads a conversation, for the paths that need the record as
// it stands AFTER their own write.
func (r *Router) conversation(ctx context.Context, name string) (*state.ConversationRecord, error) {
	conv, _, err := r.Conversations.Get(ctx, state.Key(name))
	if err != nil {
		return nil, err
	}
	return &conv, nil
}

// env is what the delivery helpers read through.
func (r *Router) env() Env {
	return Env{Reader: r.Reader, Blobs: r.Blobs, Conversations: r.Conversations, Namespace: r.Namespaces.Control}
}

// appendInput queues item on the conversation, re-reading the record on a lost
// race (state.Mutate).
func (r *Router) appendInput(ctx context.Context, conv *state.ConversationRecord, item state.InputItem) error {
	_, err := state.Mutate(ctx, r.Conversations, state.Key(conv.Name), func(rec *state.ConversationRecord) error {
		rec.Inputs = append(rec.Inputs, item)
		// A person's message is a root input: it opens a fresh budget window.
		if rec.Budget != nil {
			rec.Budget.ResetForInput(time.Now(), rec.CreatedAt)
		}
		return nil
	})
	return err
}

func newInputID() string {
	return "in-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}
