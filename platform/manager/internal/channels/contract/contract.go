// Package contract is what the channels module accepts and answers to the
// modules around it: the questions a signal asks about a chat surface, the
// delivery of a notice on it, the in-place answer of a chat command, and the
// module's own verbs — its reconcile commands, the get/ack/done delivery of an
// op to an adapter, an adapter's status report and the one fan-out of a
// conversation's thread. It carries plain data — no CRD type, no client
// (manager-modulith design D4).
package contract

import "time"

// ChannelQuery asks whether a Channel exists.
type ChannelQuery struct {
	Name string `json:"name"`
}

// ChannelExists answers a ChannelQuery.
type ChannelExists struct {
	Exists bool `json:"exists"`
}

// ChatTextQuery asks how a chat payload reads: as the addressed form
// `/<name> <task>`, and whether it is a command whose whole result is a reply.
type ChatTextQuery struct {
	Text string `json:"text"`
}

// ChatText answers a ChatTextQuery.
type ChatText struct {
	// Addressed is true when the text parsed as `/<name> ...`.
	Addressed bool `json:"addressed"`
	// Target and Task are the name and the rest of an addressed text.
	Target string `json:"target,omitempty"`
	Task   string `json:"task,omitempty"`
	// AnswersInPlace is true for a command that only answers — the listing,
	// /close, /exit, a bare /<name> — and opens and continues nothing.
	AnswersInPlace bool `json:"answersInPlace,omitempty"`
}

// Choice is one pick a notice offers.
type Choice struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}

// Notify posts a warning on the Channel a chat signal came from, linked to the
// message that provoked it. It is fire-and-forget: a lost notice loses no
// fact.
type Notify struct {
	Channel   string   `json:"channel"`
	InReplyTo string   `json:"inReplyTo,omitempty"`
	Text      string   `json:"text"`
	Choices   []Choice `json:"choices,omitempty"`
}

// Notified answers a Notify.
type Notified struct{}

// AnswerCommand answers, in place, a chat command typed on a general surface.
type AnswerCommand struct {
	Channel string `json:"channel"`
	Text    string `json:"text"`
	Sender  string `json:"sender,omitempty"`
	// Message is the transport's own handle for the message that arrived.
	Message string `json:"message,omitempty"`
	Reader  string `json:"reader,omitempty"`
}

// The outcomes of an AnswerCommand.
const (
	// OutcomeAnswered: the command was answered; nothing is left to store.
	OutcomeAnswered = "answered"
	// OutcomeNoChannel: the Channel is unknown — nowhere to answer.
	OutcomeNoChannel = "no-channel"
	// OutcomeNotACommand: the text is not an in-place command.
	OutcomeNotACommand = "not-a-command"
)

// Answered answers an AnswerCommand.
type Answered struct {
	Outcome string `json:"outcome"`
}

// ReconcileChannel sets Served (and the advisory ConfigValid and IconFetched)
// on one Channel by its key, or releases nothing of one that is gone — its
// adapter-state keys are released by the trigger.
type ReconcileChannel struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileChannelAdapter renders the workload of one ChannelAdapter by its
// key.
type ReconcileChannelAdapter struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileResult is what a reconcile command answers: when to look again. The
// zero value is "done until something changes".
type ReconcileResult struct {
	RequeueAfter time.Duration `json:"requeueAfter,omitempty"`
}

// AcknowledgeOp hands one offered op over to the adapter that read it
// (POST /channel/ops/{id}/ack). From the acknowledgement the manager never
// sends the message again.
//
// An acknowledgement the queue refuses is answered with the command library's
// codes: a message the queue does not hold is not_found, one held but not yet
// offered is conflict, and an unreachable bus is unavailable.
type AcknowledgeOp struct {
	Adapter string `json:"adapter"`
	ID      string `json:"id"`
}

// OpAcknowledged answers an AcknowledgeOp: how long the adapter has to report,
// or that the manager consumed the message at the acknowledgement.
type OpAcknowledged struct {
	// Consumed is true for a receipt adapter: the manager consumed the message
	// at the acknowledgement and nothing further is to be reported.
	Consumed bool `json:"consumed"`
	// DeliveryTTLSeconds is how long the adapter has to report done or failed;
	// with no report by then the manager fails the message and never resends
	// it. Zero when Consumed.
	DeliveryTTLSeconds int `json:"deliveryTtlSeconds"`
}

// CompleteOp reports an acknowledged op's outcome (POST /channel/ops/{id}/done).
// A report with an empty ThreadID and Error is a valid success: it is how
// close-topic reports, and how any op says "done, nothing to report".
type CompleteOp struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId,omitempty"`
	Error    string `json:"error,omitempty"`
}

// OpCompleted answers a CompleteOp. Duplicate completions are legal
// (at-least-once delivery), so a CompleteOp always succeeds.
type OpCompleted struct{}

// SetChannelStatus is an adapter's report of whether a Channel it serves
// works (POST /channel/channels/{name}/status).
type SetChannelStatus struct {
	Channel string `json:"channel"`
	Ready   bool   `json:"ready"`
	// Reason overrides the verdict's default reason when set.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ChannelStatusSet answers a SetChannelStatus.
type ChannelStatusSet struct{}

// FanOutThread enqueues every thread entry a conversation owes — each input,
// each tracked run's reply, the escalation digest and the reopen notice — to
// the queue of every bound channel, in the order they happened. It is the one
// fan-out point: no other command enqueues a thread entry. The conversation is
// read by its name, with its runs, when the command runs.
type FanOutThread struct {
	Conversation string `json:"conversation"`
}

// ThreadFannedOut answers a FanOutThread.
type ThreadFannedOut struct {
	// Owed names every channel still owed a run reply, which the reconcile the
	// thread triggers comes back for.
	Owed []string `json:"owed,omitempty"`
}
