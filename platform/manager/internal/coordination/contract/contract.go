// Package contract is what the coordination module accepts and answers to the
// modules and edges around it: the coordinator verbs (`invoke`, the scoped
// `close`, `escalate`), the reads a coordinating agent makes of its own
// subtree, the authentication of a caller, and the reconcile command of the
// Coordinator kind. It carries plain data — no CRD type, no client
// (manager-modulith design D4).
//
// The refusals a verb answers with are named here too, so the HTTP edge can
// tell a scope refusal from a missing target without importing the module's
// rules.
package contract

import (
	"errors"
	"time"
)

// The refusals a coordinator verb answers with. A handler reports one wrapped
// in the closed command-library vocabulary, so errors.Is still reaches it.
var (
	ErrNotCoordinatorRoot = errors.New("caller is not a Coordinator's own conversation")
	ErrUnknownAgent       = errors.New("no such agents[] entry")
	ErrCoordinatorCycle   = errors.New("would repeat a Coordinator already in this coordination")
	ErrMaxAgents          = errors.New("maxAgents reached")
	// ErrMaxParallelMembers is a RETRYABLE refusal, unlike ErrMaxAgents: the
	// conversation stays open and the same invoke succeeds once a working
	// member has reported.
	ErrMaxParallelMembers = errors.New("maxParallelMembers reached: wait for a working member to report its result, then invoke again")
	ErrOutOfScope         = errors.New("out of scope: not the caller itself, a direct member, or an open root of the caller's own Coordinator")
	// ErrOutOfSubtree refuses `read` and `get_tree`: their bound is the caller's
	// own subtree only, with no coordinator-sibling widening, so a refusal must
	// not read as though a sibling root were in scope.
	ErrOutOfSubtree = errors.New("out of scope: not the caller itself or within its own subtree")
	// ErrCannotCloseHumanRoot refuses the widened Coordinator-owner close bound
	// for a conversation a person started.
	ErrCannotCloseHumanRoot = errors.New("out of scope: a conversation a person started is closed only by that person, never by the Coordinator")
	// ErrNoCoordinatorScope refuses the Coordinator-owner reach class for a
	// caller that resolves to no Coordinator at all.
	ErrNoCoordinatorScope = errors.New("caller does not act for any Coordinator")
	// ErrCallerClosed refuses `invoke` from a Closed caller: Closed is inert.
	ErrCallerClosed = errors.New("refused: the calling conversation is closed")
	// ErrWrongToken is answered, never with more detail, when a presented token
	// does not re-derive to the identity the caller declared.
	ErrWrongToken = errors.New("token does not match the declared identity")
)

// The two reach classes a caller authenticates into.
const (
	// ReachConversation: the caller is a Coordinator's own conversation, named
	// by its own `coordinatorRef`.
	ReachConversation = "conversation"
	// ReachActing: the caller resolves which Coordinator it acts for by walking
	// `causedBy` to its uncaused root, so a plain member qualifies too.
	ReachActing = "acting"
)

// AuthenticateCaller proves a presented bearer token against the conversation
// the caller declares (its ID, the runtime's CONVO_ID), by re-deriving the
// token — nothing is stored. A name naming nothing, a closed-out record and a
// wrong token all fail identically.
type AuthenticateCaller struct {
	ConversationID string `json:"conversationId"`
	Token          string `json:"token"`
	// Reach is ReachConversation or ReachActing.
	Reach string `json:"reach"`
}

// Caller is an authenticated calling conversation.
type Caller struct {
	Name string `json:"name"`
}

// AuthenticateChannelReader proves a channel-reader token against the Channel
// it declares — the second reach class, which reaches only the projection of
// the conversations threaded on its channel.
type AuthenticateChannelReader struct {
	Channel string `json:"channel"`
	Token   string `json:"token"`
}

// ChannelReader is an authenticated Channel.
type ChannelReader struct {
	Name string `json:"name"`
}

// InvokeMember is the manager's half of the MCP `invoke(agent, task)` verb:
// resolve the named `agents[]` entry against the Coordinator the caller acts
// for, refuse a cycle or a spent budget, then create or attach a member
// conversation and hand it the task.
type InvokeMember struct {
	// Caller is the calling conversation's name.
	Caller string `json:"caller"`
	Agent  string `json:"agent"`
	Task   string `json:"task"`
}

// MemberInvoked is what `invoke` reports — created or attached, never a result:
// invocation is asynchronous by design.
type MemberInvoked struct {
	Member  string `json:"member"`
	Created bool   `json:"created"`
}

// CloseCoordinated is the MCP `close(conversation, reason)` verb: Conversation
// is the TARGET, Caller the acting conversation whose scope the close is
// checked against — the two are only sometimes the same. The scope check gates
// the whole cascade and runs before any of it is enqueued.
type CloseCoordinated struct {
	Conversation string `json:"conversation"`
	Caller       string `json:"caller"`
	Reason       string `json:"reason"`
}

// IdempotencyKey is one coordinated close per target.
func (c CloseCoordinated) IdempotencyKey() string { return "coordinate-close:" + c.Conversation }

// CoordinatedClosed answers a CloseCoordinated.
type CoordinatedClosed struct{}

// Escalate is the MCP `escalate(message)` verb, and the one path every budget
// edge takes: Conversation is the escalating conversation itself, Reason the
// message or digest. A root hands the thread to a person and closes nothing; a
// member closes itself and bubbles the result to its parent.
type Escalate struct {
	Conversation string `json:"conversation"`
	Reason       string `json:"reason"`
}

// IdempotencyKey is one escalation per conversation.
func (c Escalate) IdempotencyKey() string { return "escalate:" + c.Conversation }

// Escalated answers an Escalate.
type Escalated struct{}

// StampMove records on the caller's inflight run that a verb just accepted was
// a move: a coordinating agent that delegated or decided has made one, however
// the verb ends.
type StampMove struct {
	Conversation string `json:"conversation"`
}

// MoveStamped answers a StampMove.
type MoveStamped struct{}

// Projection is the bounded view both reach classes get of a conversation:
// never a transcript, never a run, never the input queue.
type Projection struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Brief       string `json:"brief,omitempty"`
	Phase       string `json:"phase,omitempty"`
	Pipeline    string `json:"pipeline,omitempty"`
	CloseReason string `json:"closeReason,omitempty"`
}

// ReadQuery is a resolved read: exactly one reach is set — a conversation
// caller reading its own subtree, or a channel reader listing every
// conversation threaded on its channel.
type ReadQuery struct {
	Caller  string `json:"caller,omitempty"`
	Channel string `json:"channel,omitempty"`
	Target  string `json:"target,omitempty"`
}

// Read answers a ReadQuery in its two shapes: a channel reach lists
// projections, a conversation reach is one.
type Read struct {
	Conversations []Projection `json:"conversations,omitempty"`
	Conversation  *Projection  `json:"conversation,omitempty"`
}

// ListAgents asks for the calling Coordinator's own `agents[]` entries.
type ListAgents struct {
	Caller string `json:"caller"`
}

// AgentEntry is `list_agents`' whole answer per entry: a name and a
// description, never the target `capabilityRef` or `coordinatorRef`.
type AgentEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Agents answers a ListAgents.
type Agents struct {
	Agents []AgentEntry `json:"agents"`
}

// ReadTree asks for the caller's subtree rooted at Target (default: the
// caller itself).
type ReadTree struct {
	Caller string `json:"caller"`
	Target string `json:"target,omitempty"`
}

// TreeNode is `get_tree`'s answer: the projection of one conversation plus its
// own direct members, recursively.
type TreeNode struct {
	Projection
	Members []*TreeNode `json:"members,omitempty"`
}

// ListOpenRoots asks for the open roots of the Coordinator the caller acts for.
type ListOpenRoots struct {
	Caller string `json:"caller"`
}

// OpenRoot is one row of `list_open_roots`: the projection shape plus the
// `agents[]` entry names of the root's own direct members.
type OpenRoot struct {
	Name    string   `json:"name"`
	Title   string   `json:"title,omitempty"`
	Brief   string   `json:"brief,omitempty"`
	Phase   string   `json:"phase,omitempty"`
	Members []string `json:"members,omitempty"`
}

// OpenRoots answers a ListOpenRoots.
type OpenRoots struct {
	Roots []OpenRoot `json:"roots"`
}

// ReconcileCoordinator validates one Coordinator by its key: its own
// capability, the sources and channels it names and every `agents[]` entry,
// then sets the Ready condition.
type ReconcileCoordinator struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileResult is what a reconcile command answers: when to look again. The
// zero value is "done until something changes".
type ReconcileResult struct {
	RequeueAfter time.Duration `json:"requeueAfter,omitempty"`
}
