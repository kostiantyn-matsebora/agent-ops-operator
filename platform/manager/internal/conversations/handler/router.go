// Transport-neutral inbound routing shared by every channel type. A channel
// carries conversations OUTPUT ONLY now (channel-output-only design D-f):
// there is no channel-side inbound route any more, and every reply reaches
// the manager as a chat signal carrying conversationId, resolved by the
// httpapi reply-signal lane (resolveReply, HandleAddressedReply below) —
//
//	addressed reply, known conversation  -> reply input on that conversation
//	addressed reply, unknown/unbound/closed/mismatched -> refused upstream
//
// CHANNELS DO NOT ORIGINATE EITHER. A Conversation is born only from a signal
// routed against a SignalSource some Ready Pipeline claims, so who answers is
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
package handler

import (
	"context"
	"strconv"
	"strings"
	"time"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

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
	// Inputs is the conversations' input queue: every input this router creates
	// is submitted to it. Nil is the legacy-only router, which appends to the
	// record's own inputs (removed with the legacy dispatch, task 4.1).
	Inputs *inputqueue.Queue
	// Namespaces is the control/conversations pair (split-conversation-
	// namespace). Every wiring read (Pipeline, Coordinator, AgentProfile,
	// AgentRuntime, Channel) names Namespaces.Control; the one pod read
	// (ReleaseRuntime) names Namespaces.Conversations.
	Namespaces kernel.Namespaces
	Ops        *Outbox
	// Peers reaches the modules around: wiring's addressing, runtimes' resolution.
	Peers Peers
	// Activity records the inbound hop. Nil is inert.
	Activity *activity.Log
}

// appendReplyInput queues text as an ordinary reply input on conv, attributed
// to ch and sender, then fans it out and acks every bound channel. The tail
// every reply shares once self-input, a Closed target and any typed command
// have already been ruled out — HandleAddressedReply (below) is the one
// caller now that a channel carries no inbound route of its own
// (channel-output-only design D-f retired HandleMessage, the bound-thread
// counterpart this used to share with).
func (r *Router) appendReplyInput(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, text, sender string) error {
	busy := conv.Inflight != nil || inputqueue.Queued(ctx, r.Inputs, conv.Name) > 0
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
	if p := claimants.PipelineForConversation(ctx, r.Reader, r.Namespaces.Control, conv); p != nil {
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
	r.FanOutSend(ctx, conv, channelscontract.Notice(ack))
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
	if r.isCloseCommand(ctx, text) {
		return ReplyCommandPerformed, r.CloseConversation(ctx, conv)
	}
	if r.isExitCommand(ctx, text) {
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
const ListCommand = channelscontract.ListCommand

// RetiredListCommand is the former name. It keeps WORKING, because it is
// published in installs already and a dead command is a poor way to learn about
// a rename — but nothing offers it, registers it or prints it, so nobody learns
// it from us again.
const RetiredListCommand = channelscontract.RetiredListCommand

// CloseCommand is the name /close parses to — a "pipeline" that ends a
// conversation rather than starting one.
const CloseCommand = channelscontract.CloseCommand

// isCloseCommand recognises /close and its bot-suffixed form (/close@SomeBot).
// Deliberately strict about trailing text: "/close the incident once you have
// filed it" is an instruction for the agent, not a command for the manager.
func (r *Router) isCloseCommand(ctx context.Context, text string) bool {
	cmd := r.Peers.ParseAddressing(ctx, text)
	return cmd.Parsed && cmd.Pipeline == CloseCommand && cmd.Rest == ""
}

// ExitCommand is the name /exit parses to — a "pipeline" that releases a
// conversation's runtime rather than starting one.
//
// One word from /close and a world away from it: /exit frees the pod and leaves
// the conversation open, /close ends the conversation and archives its thread.
// That is why both are named in the Pipeline listing and in every reply either
// one produces.
const ExitCommand = channelscontract.ExitCommand

// isExitCommand recognises /exit and its bot-suffixed form, with the same
// strictness as /close: "/exit the maintenance window once the rollout drains"
// is an instruction for the agent.
func (r *Router) isExitCommand(ctx context.Context, text string) bool {
	cmd := r.Peers.ParseAddressing(ctx, text)
	return cmd.Parsed && cmd.Pipeline == ExitCommand && cmd.Rest == ""
}

// Speaker is who typed a command, and the message it arrived in.
type Speaker struct {
	// Sender is the display name of the person.
	Sender string
	// MessageID is the id of the message carrying the command.
	MessageID string
	// Reader is the opaque per-channel key of the person, for read marks.
	Reader string
}

const (
	titlePrefixTask    = "🛠 "
	titlePrefixProfile = "🤖 "
)

// ClosedConversationNotice is the fixed reply a message into a Closed
// conversation's thread gets — read-only, no state change, which is what
// lets httpapi's accept step (async-command-bus design D-9) answer it
// immediately, with no task, exactly as resolveReply's own closed branch
// (replysignal.go) does when it reaches the same state on a race.
func ClosedConversationNotice() channelscontract.Message {
	return channelscontract.Notice("This conversation is closed, so nothing here reaches the agent. " +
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
	return nil, nil //nolint:nilnil // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
}

// FanOutSend posts ONE SEMANTIC MESSAGE to every bound channel of a
// conversation, each in its own thread (channels without a binding yet are
// skipped — their topic catches up via reconciliation).
//
// Each adapter renders it independently, so the same answer may look different
// on Telegram and on the web. That is the point of fanning out meaning rather
// than markup.
func (r *Router) FanOutSend(ctx context.Context, conv *state.ConversationRecord, msg channelscontract.Message) {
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
	if r.Ops == nil || len(conv.ChannelRefs) == 0 {
		return map[string]bool{}
	}
	owed, err := r.Peers.FanOutThread(ctx, conv.Name)
	if err != nil {
		log.FromContext(ctx).Error(err, "fan out the thread", "conversation", conv.Name)
	}
	return owed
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

// appendInput queues item on the conversation, re-reading the record on a lost
// race (state.Mutate).
func (r *Router) appendInput(ctx context.Context, conv *state.ConversationRecord, item state.InputItem) error {
	// A person's message is a root input: it opens a fresh budget window,
	// in the one record write beside the submit.
	return r.Inputs.Submit(ctx, conv.Name, item.ID, item, func(rec *state.ConversationRecord) {
		if rec.Budget != nil {
			rec.Budget.ResetForInput(time.Now(), rec.CreatedAt)
		}
	})
}

func newInputID() string {
	return "in-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}
