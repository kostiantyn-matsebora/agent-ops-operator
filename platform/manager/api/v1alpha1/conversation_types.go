package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConversationSpec pins a conversation to its chat surfaces and an agent
// profile, and carries its queue of work units (append-only; pruned once
// processed).
//
// +kubebuilder:validation:XValidation:rule="!(has(self.workspaceRepos) && has(self.workspaceSubPath))",message="workspaceRepos and workspaceSubPath are mutually exclusive"
type ConversationSpec struct {
	// CausedBy is set when this conversation was created by the `invoke`
	// verb on another conversation, rather than by a signal or a chat
	// command. MATERIALIZED at creation, never set by hand.
	//
	// Independent of CoordinatorRef: a conversation may carry both when a
	// Coordinator was invoked from inside another coordination — it is then
	// simultaneously a MEMBER of its own parent and the ROOT of its own
	// members.
	// +optional
	CausedBy *Provenance `json:"causedBy,omitempty"`
	// CoordinatorRef names the Coordinator this conversation is itself the
	// ROOT of — set only for a conversation the `invoke` verb (or an
	// addressed/claimed signal) originated FROM a Coordinator, exactly as
	// PipelineRef is set for one originated from a Pipeline. The two refs
	// are mutually exclusive: a conversation has exactly one originating
	// wiring object.
	//
	// PROVENANCE, never wiring — nothing resolves the Coordinator's
	// agents[], sources or channels through this ref at dispatch time; those
	// were already snapshotted at creation (ChannelRefs carries the
	// Coordinator's own channels, bound unconditionally — see ChannelRefs'
	// own comment — and status.budget carries the limits). It exists so
	// `invoke` knows which Coordinator's `agents[]` this conversation may
	// invoke from, and so a nested cycle guard can name the Coordinator
	// repeated.
	// +optional
	CoordinatorRef *ObjectRef `json:"coordinatorRef,omitempty"`
	// EscalationChannelRefs is the SNAPSHOT of the originating Coordinator's
	// own `channelRefs`, taken at creation — set only alongside CoordinatorRef,
	// and only for an UNCAUSED root (a member never binds it).
	//
	// UNCONDITIONALLY BOUND INTO ChannelRefs AT CREATION TOO
	// (coordinator-unconditional-channels): any open coordinator root must be
	// reachable by a human from the moment it exists, whether or not its agent
	// ever calls `escalate` — exactly as a Pipeline's own `channelRefs` already
	// are. `escalate` no longer binds anything; it posts into a thread already
	// open. This field survives as its own PROVENANCE — the Coordinator's own
	// declared set, as opposed to ChannelRefs, which for a chat-addressed root
	// may additionally carry the one channel it was addressed from. Editing
	// the Coordinator's `channelRefs` after creation changes nothing here,
	// exactly as editing its `limits` cannot reach the budget already
	// snapshotted into status.
	// +optional
	EscalationChannelRefs []ObjectRef `json:"escalationChannelRefs,omitempty"`
	// TurnLimit is the ceiling on the model turns ONE run of this conversation
	// may take. Set at creation on a coordinator's MEMBER, from the
	// Coordinator's `limits.maxMemberTurns` as snapshotted into its parent's
	// budget, and never edited after. Zero means unset: only the profile's own
	// `maxTurns` applies.
	// +optional
	TurnLimit int32 `json:"turnLimit,omitempty"`
	// ChannelRefs — every listed channel mirrors the whole conversation (own
	// thread per channel, replies and acks fanned out). Empty = chat-less
	// (HTTP-only / shadow). For a Coordinator-rooted conversation this is
	// bound from the Coordinator's own `channelRefs` at creation, the same way
	// a Pipeline's is (coordinator-unconditional-channels) — never left empty
	// pending an `escalate` call.
	// +optional
	ChannelRefs []ObjectRef `json:"channelRefs,omitempty"`
	ProfileRef  ObjectRef   `json:"profileRef"`
	// PipelineRef names the Pipeline that ORIGINATED this conversation.
	//
	// PROVENANCE, NEVER WIRING. It is written once at creation and read for
	// exactly two things: scoping conversation REUSE, and ATTRIBUTION in
	// displays. Nothing resolves a profile, a channel set or a capability
	// through it — those come from the materialized fields beside it, which is
	// what keeps editing or deleting the Pipeline from re-wiring a conversation
	// already running. Resolving anything through this ref would undo that.
	//
	// It exists because a source is SHAREABLE: two Pipelines listing one source
	// both open a conversation per signal, and those conversations carry the
	// same correlationId. Without the ref, the second Pipeline's next signal would
	// be absorbed by the first Pipeline's conversation and run under the wrong
	// profile with the wrong tools. It also replaces attribution-by-inference,
	// which went blank exactly when two Pipelines wired identically.
	//
	// Absent on conversations predating the field. Nothing backfills it —
	// inference is what it replaces — so an empty ref is read conservatively
	// (see internal/signalroute's reusableBy: reusable only while ONE Ready
	// Pipeline serves the source).
	// +optional
	PipelineRef *ObjectRef `json:"pipelineRef,omitempty"`

	// Signal is what the ORIGINATING SIGNAL was, for attribution.
	//
	// PROVENANCE, exactly like PipelineRef: written once at creation, read only
	// for display, and nothing is ever resolved through it.
	//
	// It is on the CONVERSATION because a conversation has exactly one
	// originating signal — reuse is scoped to one correlationId and one
	// pipeline, so every signal that lands here came from the same source
	// carrying the same correlation id.
	//
	// IT USED TO LIVE ONLY ON THINGS BUILT TO BE PRUNED. The source was on
	// `spec.inputs[].origin.name`, which `pruneProcessed` empties, and the
	// labels were on the `ConversationInput`, which is DELETED with the queue
	// entry. So a finished conversation kept its answer, kept the question, and
	// could not say what started it — a viewer showed the phase, the profile
	// and the pipeline of an alert and not the source that fired it or a single
	// one of its labels. The same loss `status.runs[].inputs[]` was added to
	// fix, two fields over.
	//
	// Absent on conversations created before this field, and on anything a
	// channel started. Render it as absent rather than guessing.
	// +optional
	Signal *SignalProvenance `json:"signal,omitempty"`
	// Title is bounded by MaxConversationTitle — see that constant's own
	// comment for why a cap belongs HERE despite the message-body rule
	// against transport-shaped limits.
	// +optional
	// +kubebuilder:validation:MaxLength=500
	Title string `json:"title,omitempty"`
	// CorrelationID is the adopted initiationId of the signal that opened
	// this conversation — the sender-minted correlation identity equality
	// routing matches on. It replaces the derived Signature and the
	// agentops.dev/signature-hash label: the manager routes by pure id
	// equality now, nothing is computed from labels any more.
	//
	// OPAQUE. The manager compares it only for equality and never parses,
	// derives or interprets it.
	//
	// WRITTEN ONCE AT CREATION, like PipelineRef and Signal above — reopening,
	// re-wiring or reconciling this conversation never changes it.
	//
	// Absent on a conversation created before this field existed. NEVER
	// backfilled — equality routing simply never matches a legacy
	// conversation, so a recurrence opens a new one beside it rather than
	// risking a wrong merge.
	//
	// Not to be confused with ID (metadata.uid), the conversation's system
	// identity — this is the correlation key, shared by many conversations
	// over time (conversation-identity).
	// +optional
	CorrelationID string `json:"correlationId,omitempty"`
	// OriginReader records WHO started this conversation, so their own read
	// watermark can be stamped the moment their thread is created — the person
	// who typed the request has by definition seen it, and presenting it back
	// to them as unread before any answer exists is the one case the watermark
	// rule gets plainly wrong.
	//
	// Written once at creation and read EXACTLY ONCE, when the binding on its
	// channel is established. It is provenance in the same sense as
	// PipelineRef: nothing resolves anything through it, and it grants nothing.
	//
	// The key is OPAQUE — the originating surface's own salted hash, in that
	// surface's key space, which is why the channel is recorded beside it. No
	// identity is stored, here or anywhere else on this object.
	// +optional
	OriginReader *OriginReader `json:"originReader,omitempty"`
	// Toolsets / MCPConfigs are the originating Pipeline's tooling bindings,
	// snapshotted at creation like ChannelRefs and ProfileRef: materialized
	// per-conversation state, NOT wiring — nothing sets them by hand, and
	// re-wiring the pipeline affects only new conversations. Only the refs are
	// snapshotted; the referenced CRs' CONTENT is re-read at every use, so
	// editing a toolset or config reaches running conversations. Every
	// origination has a Pipeline behind it — a signal of any kind through a
	// claimed source, or a chat command naming one — and a conversation whose
	// Pipeline declared no bindings carries none, because nothing else supplies
	// them: profiles carry no capabilities at all.
	// +optional
	Toolsets *ToolsetBinding `json:"toolsets,omitempty"`
	// +optional
	MCPConfigs *ToolingBinding `json:"mcpConfigs,omitempty"`
	// RuntimeRef / ServiceAccountName are the originating Pipeline's execution
	// wiring, snapshotted at creation exactly as Toolsets and MCPConfigs are.
	//
	// THESE ARE THE RESOLVED NAMES, NOT THE PIPELINE'S RAW FIELDS. A
	// conversation created while its Pipeline named no runtime keeps the
	// default it actually ran with, rather than picking up a later edit to that
	// Pipeline.
	//
	// THE IDENTITY SNAPSHOT IS THE SHARPEST CASE OF THE MATERIALIZATION RULE.
	// Without it, editing a Pipeline changes what service account an INFLIGHT
	// conversation's next pod runs as — not a re-wiring inconvenience but a
	// privilege change applied to work already in progress.
	//
	// The REF is frozen and the CONTENT is not: the AgentRuntime's image, idle
	// TTL and volumes are re-read at every pod build, so correcting a runtime
	// reaches conversations already running.
	//
	// Absent on conversations predating these fields. Nothing backfills them —
	// resolution falls through to the Pipeline, the deprecated profile ref and
	// the `default` runtime, exactly as it did before.
	// +optional
	RuntimeRef *ObjectRef `json:"runtimeRef,omitempty"`
	// ServiceAccountName is the resolved identity this conversation's runtime
	// pods run as, snapshotted at creation exactly as RuntimeRef is — never
	// hand-set. Empty falls through to the runtime's own account, then the
	// release floor.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// ContextClaimName / WorkspaceClaimName are the RESOLVED claims this
	// conversation's runtime pods mount, snapshotted at creation exactly as
	// RuntimeRef and ServiceAccountName are.
	//
	// MATERIALIZED state, never hand-set. They are the answer to
	// `pipeline.spec.persistence.<volume> -> the release default -> ephemeral`,
	// computed ONCE, so that editing a Pipeline's persistence moves only
	// conversations created afterwards.
	//
	// THAT IS SHARPER HERE THAN ANYWHERE ELSE ON THIS OBJECT. Re-resolving
	// would change which volume an INFLIGHT conversation's next pod mounts —
	// work that has already written to the old one, coming back to a different
	// disk and reporting success.
	//
	// Empty means ephemeral OR a conversation predating these fields, and the
	// two behave identically: resolution falls through to the manager's
	// bootstrap default, exactly as it did before.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	ContextClaimName string `json:"contextClaimName,omitempty"`
	// WorkspaceClaimName is the resolved workspace claim, materialized at
	// creation exactly as ContextClaimName is — never hand-set, empty means
	// ephemeral.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	WorkspaceClaimName string `json:"workspaceClaimName,omitempty"`
	// WorkspaceOwnerID is the resolved workspace owner's conversation ID
	// (metadata.uid, never Name — terminology.md), snapshotted at creation
	// exactly as WorkspaceClaimName is, when the originating Coordinator
	// entry declared `workspace: shared` (member-workspace-sharing). Resolved
	// ONCE, by one hop off the parent's own already-resolved owner, never
	// walked again and never re-resolved by a later edit to the Coordinator,
	// any capability or the owner's own record.
	//
	// Empty means this conversation is its own workspace owner — either it
	// does not share, or it predates this field. A conversation recording an
	// owner mounts THAT owner's WorkspaceClaimName and subPath instead of its
	// own.
	// +optional
	WorkspaceOwnerID string `json:"workspaceOwnerID,omitempty"`
	// WorkspaceRepos is the RESOLVED `agents[].repos` selector, snapshotted
	// at creation exactly as WorkspaceOwnerID is. Non-empty only on a
	// sharing member whose entry named it. Each entry mounts at
	// `/workspace/<name>` from the owner's tree, and nothing else of the
	// owner's tree is mounted. Empty means no selector: a sharing member
	// mounts the owner's whole tree, exactly as before this field, and a
	// non-sharing conversation carries none.
	// +optional
	WorkspaceRepos []string `json:"workspaceRepos,omitempty"`
	// WorkspaceSubPath is the RESOLVED `agents[].subPath` selector,
	// snapshotted at creation exactly as WorkspaceOwnerID is. Non-empty only
	// on a sharing member whose entry named it, mutually exclusive with
	// WorkspaceRepos. Names a sub-directory of the owner's tree mounted at
	// `/workspace` in place of the owner's whole tree.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	WorkspaceSubPath string `json:"workspaceSubPath,omitempty"`
	// RepoContext is the RESOLVED repository-context setting, snapshotted at
	// creation from the originating Coordinator entry's own `repoContext`
	// (member-repo-context) exactly as the fields above are. Never resolved
	// again, so editing the entry moves only conversations created
	// afterwards.
	//
	// Empty reads as `load`. A conversation not opened through a Coordinator
	// entry carries none.
	// +kubebuilder:validation:Enum=load;omit
	// +optional
	RepoContext string `json:"repoContext,omitempty"`
	// Repositories is the RESOLVED repository list this conversation's
	// workspace checks out, snapshotted at creation exactly as RuntimeRef
	// and the claim names above — a later edit to the originating profile
	// or capability moves only conversations created afterwards
	// (multi-repo-workspace). Empty means no checkout.
	// +listType=map
	// +listMapKey=name
	// +optional
	Repositories []RepositoryEntry `json:"repositories,omitempty"`
	// AgentFile is the RESOLVED agent file location, snapshotted alongside
	// Repositories — travels with it, so a conversation whose capability
	// replaced the list with no file of its own carries none.
	// +optional
	AgentFile *AgentFileRef `json:"agentFile,omitempty"`
	// WorkingDir is the RESOLVED working directory, naming an entry in
	// Repositories, snapshotted alongside it. Empty means the workspace
	// root.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	WorkingDir string `json:"workingDir,omitempty"`
	// Deprecated: inputs wait on the input queue (the convoy queue
	// in.conversation), never on the record. The manager only reads this to move
	// an input an earlier release left here onto the queue, then clears it.
	// REMOVED IN THE NEXT RELEASE.
	// +optional
	Inputs []InputItem `json:"inputs,omitempty"`
}

// ConversationPhase is the coarse conversation state.
// +kubebuilder:validation:Enum=Pending;Idle;Queued;Working;Closed
type ConversationPhase string

const (
	// ConversationPending: created, awaiting a capacity slot; nothing
	// provisioned. No runtime pod, no chat topic, no MCP ConfigMap — the
	// conversation holds its inputs and its wiring snapshot and nothing else.
	// Distinct from Queued, which means ADMITTED with work waiting behind the
	// serial-per-conversation rule.
	ConversationPending ConversationPhase = "Pending"
	ConversationIdle    ConversationPhase = "Idle"
	ConversationQueued  ConversationPhase = "Queued"
	ConversationWorking ConversationPhase = "Working"
	// ConversationClosed: INERT BUT INTACT. Closing stopped being deletion —
	// the object, its recorded runs, its context handle and its volume state
	// all survive, which is what makes reopening mean anything.
	//
	// Exhaustively, a Closed conversation has: no runtime pod, no MCP
	// ConfigMap, no dispatch and no work units; no capacity consumed and no
	// place in the pending backlog; no membership in conversation REUSE, so a
	// matching signature opens a NEW conversation; and no place in any
	// pipeline. Everything else — spec, materialized refs, runtimeContextID,
	// runs — is untouched on purpose.
	//
	// Deletion is a SECOND verb with its own flag and its own clock, measured
	// from ClosedAt. Nothing here deletes.
	ConversationClosed ConversationPhase = "Closed"
)

// RunStatus records one completed agent run.
type RunStatus struct {
	RunID   string `json:"runId"`
	JobKind string `json:"jobKind,omitempty"`
	Status  string `json:"status"`
	// +optional
	ExitCode *int32 `json:"exitCode,omitempty"`
	// +optional
	Result string `json:"result,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
	// +optional
	InputIDs []string `json:"inputIds,omitempty"`
	// DeliveryTracked marks a run recorded by a manager that tracks delivery. It
	// is what tells an UNDELIVERED run from a PRE-UPGRADE one — both look like "a
	// completed run with no delivery markers", and both completed before the
	// current process started, so no timestamp can separate them.
	//
	// Absent (an older manager wrote the run): reconciliation records it
	// delivered without sending, so upgrading never re-posts history.
	// Set with no markers: the reply is genuinely owed and is re-enqueued.
	// +optional
	DeliveryTracked bool `json:"deliveryTracked,omitempty"`
	// Delivered names the bound channels whose thread has already received this
	// run's reply. It is what makes the reply DERIVABLE: reconciliation enqueues
	// a send for every bound thread missing from this list, so a manager restart
	// between `/work/done` and the adapter claiming the op re-derives the answer
	// instead of losing it.
	//
	// Per-THREAD rather than a per-run boolean on purpose: a fan-out to three
	// channels can be interrupted after one succeeds, and a boolean would either
	// re-post to the delivered thread or abandon the other two.
	// +optional
	Delivered []string `json:"delivered,omitempty"`
	// RoutedToParent marks a run on a conversation carrying `spec.causedBy`
	// whose result has already been appended as an input on its PARENT
	// (coordination-loop). The same derivability shape as DeliveryTracked: the
	// fast path in `/work/done` sets it once the append succeeds, and the
	// reconciler backstop re-derives a missing append from `causedBy ∧
	// !RoutedToParent` rather than from scanning the parent's own queue, which
	// pruning empties.
	//
	// Absent on a conversation with no `causedBy` — there is no parent to
	// route to, so the zero value already means "nothing owed".
	// +optional
	RoutedToParent bool `json:"routedToParent,omitempty"`
	// Inputs are the messages this run consumed, kept where the run keeps its
	// answer — so a conversation records the questions as well as the answers
	// and its whole timeline reads off status in order.
	//
	// The queue is a QUEUE: spec.inputs[] is pruned once dispatch has consumed
	// an entry, which is what stops answered work running twice, and it took
	// the only copy of what a person said with it. This is the copy that stays.
	//
	// Written in the SAME status write that marks the inputs processed, and
	// therefore strictly before the reconciler prunes them: a record written
	// afterwards would be lost by a crash in between, permanently.
	//
	// Absent on runs written before this existed. A viewer renders what it has
	// and invents nothing.
	// +optional
	Inputs []RecordedInput `json:"inputs,omitempty"`
}

// MaxRecordedInputText bounds how much of one message is inlined into a
// conversation's record. THE cap, stated once: nothing configures it, because
// an installation that could opt out of it would be an installation that could
// grow a Conversation past what etcd will store.
//
// Large payloads already live out of line in a ConversationInput for exactly
// that reason, and copying them into status would undo it.
const MaxRecordedInputText = 2000

// RecordedInput is one message a run consumed: what was said, when, and where
// it entered the system — everything a reader needs to render it without
// inference.
type RecordedInput struct {
	// ID is the input's id, the same one runs[].inputIds names.
	ID string `json:"id"`
	// +optional
	Type InputType `json:"type,omitempty"`
	// Text is the message, inlined up to MaxRecordedInputText.
	// +optional
	Text string `json:"text,omitempty"`
	// Truncated says Text is NOT the whole message — it was longer than the cap
	// and what is kept here is its beginning. A reader must present it as a
	// fragment rather than as what somebody said.
	// +optional
	Truncated bool `json:"truncated,omitempty"`
	// PayloadRef names the ConversationInput the full text was read from, when
	// there was one. A CITATION of where the message lived, not a live pointer:
	// that object is deleted with the queue entry, which is why the beginning of
	// the text is kept here rather than only referenced.
	// +optional
	PayloadRef *ObjectRef `json:"payloadRef,omitempty"`
	// Surface is the channel this message was typed on, empty when no surface
	// displayed it (an alert, a job tick, a posted task).
	// +optional
	Surface string `json:"surface,omitempty"`
	// Sender is who typed it, when a sender was named. Attribution only.
	// +optional
	Sender string `json:"sender,omitempty"`
	// Origin is this input's OriginKind, carried into the durable record so a
	// reader rehydrating a thread from `status.runs[]` alone can tell a
	// coordination-internal input (OriginMember — a task `invoke` handed down,
	// or a member's result routed back up) from an ordinary one, WITHOUT
	// re-deriving it from Surface: both an OriginMember input and a genuine
	// surfaceless signal (an alert, a job tick) record Surface as "", so Surface
	// alone cannot tell them apart. Absent on an input recorded before this
	// field existed, which reads as neither kind and renders exactly as it
	// always has.
	// +optional
	Origin OriginKind `json:"origin,omitempty"`
	// +optional
	ReceivedAt *metav1.Time `json:"receivedAt,omitempty"`
}

// Record renders one queued input as the record entry the run keeps, applying
// the inline cap in the ONE place it is applied.
//
// text is the resolved message — the inline payload, or the referenced
// ConversationInput's — and labels are that object's, so surface and sender are
// resolved by the same helpers the delivery rule uses.
func (i *InputItem) Record(text string, labels map[string]string) RecordedInput {
	rec := RecordedInput{
		ID: i.ID, Type: i.Type, PayloadRef: i.PayloadRef,
		Surface: i.OriginSurface(labels), Sender: i.OriginSender(labels),
	}
	if i.Origin != nil {
		rec.Origin = i.Origin.Kind
	}
	if !i.ReceivedAt.IsZero() {
		at := i.ReceivedAt
		rec.ReceivedAt = &at
	}
	// Rune-safe: a byte cut would halve a multi-byte character, and chat input
	// is exactly where non-ASCII shows up.
	if runes := []rune(text); len(runes) > MaxRecordedInputText {
		rec.Text, rec.Truncated = string(runes[:MaxRecordedInputText]), true
	} else {
		rec.Text = text
	}
	return rec
}

// DeliveredTo reports whether this run's reply already reached a channel.
func (r *RunStatus) DeliveredTo(channel string) bool {
	for _, c := range r.Delivered {
		if c == channel {
			return true
		}
	}
	return false
}

// InflightRun tracks the unit currently dispatched to the runtime pod.
type InflightRun struct {
	RunID string `json:"runId"`
	// Deprecated: a run names the input-queue message it consumed (taskUID). Set
	// only on a run an earlier release dispatched from the record's own input
	// list. REMOVED IN THE NEXT RELEASE.
	// +optional
	InputIDs []string `json:"inputIds,omitempty"`
	// TaskUID names the input-queue message this run was claimed from. With
	// ClaimToken it is what POST /work/done needs to settle the message, which
	// arrives in another request and possibly on another replica. Empty for a run
	// dispatched from a legacy record input.
	// +optional
	TaskUID string `json:"taskUid,omitempty"`
	// ClaimToken is the lease token the /work claim of the input-queue message
	// holds, returned on POST /work/done to settle it. Empty for a run dispatched
	// from a legacy record input.
	// +optional
	ClaimToken string `json:"claimToken,omitempty"`
	// +optional
	DispatchedAt metav1.Time `json:"dispatchedAt,omitempty"`
	// Moved records that this run made a MOVE: the manager's own
	// /coordinate/invoke, /escalate and /close handlers set it when the verb is
	// ACCEPTED for a caller with an inflight run — an attached invoke counts, an
	// escalate on an already-escalated root counts, a refused verb and a read
	// set nothing. /work/done reads it to judge a Coordinator root's turn
	// (coordination-loop: every root turn ends in a move) and consumes it with
	// the rest of the inflight entry, so it survives nowhere else. The evidence
	// is the manager's own — a runtime's report never sets it, whatever
	// `toolCalls[]` says.
	// +optional
	Moved bool `json:"moved,omitempty"`
}

func init() {
	SchemeBuilder.Register(&Conversation{}, &ConversationList{})
}
