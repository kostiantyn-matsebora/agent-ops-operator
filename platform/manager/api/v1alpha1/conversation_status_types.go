package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConversationStatus is the observed state.
type ConversationStatus struct {
	// +optional
	Phase ConversationPhase `json:"phase,omitempty"`
	// Threads: one binding per bound channel whose topic has been created.
	// +optional
	Threads []ThreadBinding `json:"threads,omitempty"`
	// RuntimeContextID is the RUNTIME's opaque handle for this conversation's
	// accumulated context — every message, tool call and model response it has
	// built up. The manager stores it and hands it back on the next work unit;
	// it never interprets it and never assumes where the context lives (session
	// files on a volume, a thread id at a vendor API, rows in a database are all
	// valid, and none of them are distinguishable from here).
	//
	// Named for what agent-ops means, not for one backend's word: "session" is
	// claude-code's noun, and a vendor's noun in this API would teach every later
	// reader that the operator knows what is inside the handle.
	//
	// LATEST-WINS. Every completed run's reported handle replaces this one. It
	// was write-once, which was unsound: a run may legitimately end in a
	// different context than it was asked to continue, and keeping the first
	// handle then named something that no longer existed — so every later
	// message repeated the same failed continuation and one recoverable loss
	// became permanent.
	// +optional
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	// SessionID is the former name of RuntimeContextID.
	//
	// DEPRECATED, and retained for exactly one release so the rename cannot do
	// the harm this field exists to prevent: it is still DECODED, so a
	// conversation written by an older manager is adopted rather than losing its
	// handle at the moment of upgrade. Readers must prefer RuntimeContextID and
	// fall back to this; writers must only ever set RuntimeContextID.
	// +optional
	SessionID string `json:"sessionId,omitempty"`
	// +optional
	RuntimePod string `json:"runtimePod,omitempty"`
	// +optional
	Inflight *InflightRun `json:"inflight,omitempty"`
	// Last runs, newest last (bounded).
	// +optional
	Runs []RunStatus `json:"runs,omitempty"`
	// Deprecated: ids of inputs an earlier release ran from spec.inputs (bounded),
	// read only so the migration drops them rather than queueing them again.
	// REMOVED IN THE NEXT RELEASE.
	// +optional
	ProcessedInputIDs []string `json:"processedInputIds,omitempty"`
	// +optional
	LastActivity *metav1.Time `json:"lastActivity,omitempty"`
	// ClosedAt stamps the transition into phase Closed, and is the ORIGIN of the
	// delete clock — the only thing that reads it.
	//
	// A dedicated timestamp rather than the Closed condition's
	// lastTransitionTime: a condition's transition time is rewritten by any
	// reason change on the same condition, so a clock built on it can be reset
	// by an unrelated status update. This is written once, at the transition,
	// and CLEARED by a reopen — which is what stops the delete clock.
	// +optional
	ClosedAt *metav1.Time `json:"closedAt,omitempty"`
	// Budget is set only on a conversation that is itself a Coordinator's
	// root (spec.coordinatorRef non-nil) — the snapshot of that
	// Coordinator's limits, plus the running counts against them. Absent
	// on any other conversation: there is nothing to enforce.
	// +optional
	Budget *ConversationBudget `json:"budget,omitempty"`
	// EscalatedAt stamps the moment the `escalate` verb was called on this
	// conversation — an UNCAUSED root only; a caused member escalates by
	// closing instead (see CloseReason) and never sets this.
	//
	// Its threads were already open at creation
	// (coordinator-unconditional-channels), so this no longer gates DeliverInputs
	// at all — it is the record of the agent's decision, not a bind moment.
	// +optional
	EscalatedAt *metav1.Time `json:"escalatedAt,omitempty"`
	// EscalationMessage is the digest the escalating agent supplied, snapshotted
	// at the same moment as EscalatedAt so the reconciler can post it into
	// each already-bound channel's thread once that thread exists — the
	// ensure-topic enqueue and the topic actually being created by the adapter
	// are two separate moments, so the message has to sit somewhere between
	// them.
	// +optional
	// +kubebuilder:validation:MaxLength=2000
	EscalationMessage string `json:"escalationMessage,omitempty"`
	// CloseReason is why the MCP `close` verb (or an internal
	// `budget-exceeded` close) ended this conversation. Required by that
	// verb; absent when `/close` ended it from a surface, or when nothing
	// has closed it — a reader must not infer a reason from silence.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	CloseReason string `json:"closeReason,omitempty"`
	// Brief is what this conversation is ABOUT — one or two sentences
	// somebody could recognise it by, reported by the runtime in
	// `/work/done` beside its result. LATEST-WINS, the same rule as
	// RuntimeContextID: a report omitting it leaves the stored one
	// untouched, and a runtime that never sends it leaves Title as the only
	// description.
	//
	// It reports what the conversation CONCERNS, never where it stands —
	// status already carries that, and Brief is never derived by re-reading
	// status.runs[].result: that reach is exactly what a projection built on
	// this field (a Coordinator's listing, the channel-reader token) exists
	// to withhold.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	Brief string `json:"brief,omitempty"`
	// ThreadsArchived names the bound channels whose thread has already been
	// archived by a completed close-topic op.
	//
	// This is what retires "close-topic is the ONE op not derivable from CR
	// state". It was the exception only because it was enqueued while the
	// object was disappearing, leaving nothing to record against. Closing no
	// longer deletes, so the object survives — and a Closed conversation whose
	// thread is missing from this list is an archive still owed, re-derivable
	// on the next reconcile exactly as runs[].delivered[] makes a reply
	// derivable. Per-THREAD for the same reason: a fan-out interrupted after
	// one channel must not re-archive that one or abandon the rest.
	// +optional
	ThreadsArchived []string `json:"threadsArchived,omitempty"`
	// Reopens counts how many times this conversation has been reopened.
	//
	// It is not decoration: ensure-topic op ids are STABLE per
	// conversation×channel so reconciliation can re-derive them, which means a
	// reopen's request to re-establish a thread would otherwise dedup against
	// the original topic creation and never reach the adapter. The count makes
	// each reopen's op distinct while keeping every one of them derivable.
	// +optional
	Reopens int32 `json:"reopens,omitempty"`
	// RuntimeStartFailures counts CONSECUTIVE failures to bring a runtime pod
	// up, and is reset to zero the moment one reaches Running.
	//
	// It exists to back off. A pod that cannot start for an environmental
	// reason — a volume that will not attach is the case this was built for —
	// fails again immediately if it is recreated immediately, and the resulting
	// hot loop buys nothing while filling the event stream. The count is what
	// makes the interval grow.
	//
	// Kept on status rather than in memory because the decision must survive a
	// manager restart: a process that forgets is a process that hot-loops from
	// zero every rollout, exactly when a storage incident is most likely.
	// ContextCheckpoint records the most recent SUCCESSFUL durable copy of this
	// conversation's context.
	//
	// Durable state rather than telemetry, and the distinction is load-bearing.
	// The activity log is bounded and lossy by design, but whether a
	// conversation has a usable context after a crash decides whether it can
	// continue at all — so it cannot depend on a record that may have been
	// evicted from a ring buffer.
	//
	// Written ONLY when a checkpoint actually transferred data. A skipped
	// checkpoint writes nothing: recording every skip would patch every
	// conversation on every interval forever, which is precisely the write
	// amplification that suppressed signals already avoid by writing cooldown
	// only on admission.
	// +optional
	ContextCheckpoint *ContextCheckpoint `json:"contextCheckpoint,omitempty"`
	// +optional
	RuntimeStartFailures int32 `json:"runtimeStartFailures,omitempty"`
	// LastRuntimeStartFailure stamps the most recent reap of a pod that never
	// started. Together with RuntimeStartFailures it is the whole of the
	// backoff state — the delay is derived from the two, never stored, so
	// nothing can disagree about when the next attempt is due.
	// +optional
	LastRuntimeStartFailure *metav1.Time `json:"lastRuntimeStartFailure,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Thread returns this conversation's binding on a channel, or nil when the
// channel holds no thread here.
func (s *ConversationStatus) Thread(channel string) *ThreadBinding {
	for i := range s.Threads {
		if s.Threads[i].Channel == channel {
			return &s.Threads[i]
		}
	}
	return nil
}

// UnreadFor reports whether a channel's thread on this conversation has activity
// the given reader has not been reported read up to. A channel with NO binding
// is never unread: with no thread there is no watermark and no claim to make.
//
// An empty reader asks the channel-wide question.
func (s *ConversationStatus) UnreadFor(channel, reader string) bool {
	t := s.Thread(channel)
	if t == nil {
		return false
	}
	return t.Unread(s.LastActivity, reader)
}

// ThreadArchived reports whether this conversation's thread on a channel has
// already been archived.
func (s *ConversationStatus) ThreadArchived(channel string) bool {
	for _, c := range s.ThreadsArchived {
		if c == channel {
			return true
		}
	}
	return false
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=conv
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Profile",type=string,JSONPath=`.spec.profileRef.name`
// +kubebuilder:printcolumn:name="Thread",type=string,JSONPath=`.status.threads[0].threadId`
// +kubebuilder:printcolumn:name="Runtime",type=string,JSONPath=`.status.runtimePod`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Conversation is one incident/task conversation: chat threads (one per bound
// channel, all mirroring the same exchange), an agent session, and a queue of
// work units executed strictly serially.
type Conversation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ConversationSpec   `json:"spec,omitempty"`
	Status ConversationStatus `json:"status,omitempty"`
}

// ContextID returns the runtime's context handle for this conversation, or "".
//
// THE ONE PLACE the deprecated spelling is read. Prefer the current field, fall
// back to the old one so a conversation written before the rename keeps its
// handle across the upgrade instead of restarting its context — which is the
// exact failure this whole area exists to prevent, and would have been
// self-inflicted by a rename that simply moved the field.
//
// Callers use this rather than touching either field, so removing the fallback
// after one release is a one-line change here.
func (c *Conversation) ContextID() string {
	if c.Status.RuntimeContextID != "" {
		return c.Status.RuntimeContextID
	}
	return c.Status.SessionID
}

// SetContextID records the runtime's handle, writing ONLY the current field and
// retiring the deprecated one so an adopted conversation stops carrying both.
func (c *Conversation) SetContextID(id string) {
	c.Status.RuntimeContextID = id
	c.Status.SessionID = ""
}

// ThreadFor returns the thread id bound for a channel, or nil.
//
// An empty ThreadID is treated the same as no binding at all: a binding may
// now exist carrying only a Claim (durable-chat-ops-broker) while its topic is
// still being created, and every caller here answers "has a thread to post
// to", never "is there bookkeeping for this channel yet".
func (c *Conversation) ThreadFor(channel string) *string {
	for i := range c.Status.Threads {
		if c.Status.Threads[i].Channel == channel && c.Status.Threads[i].ThreadID != "" {
			return &c.Status.Threads[i].ThreadID
		}
	}
	return nil
}

// BoundTo reports whether the conversation references a channel.
func (c *Conversation) BoundTo(channel string) bool {
	for i := range c.Spec.ChannelRefs {
		if c.Spec.ChannelRefs[i].Name == channel {
			return true
		}
	}
	return false
}

// SameOrigin reports whether c and other were originated by the SAME
// Pipeline or the SAME Coordinator — the scoping equality routing and
// reopen's at-most-one-open check both apply on top of a correlationId
// match (pipeline-model: "a signal MAY only be appended to an open
// conversation originated by the SAME Pipeline"). The two refs are mutually
// exclusive, and a conversation naming NEITHER predates both fields — never
// a match, since nothing backfills them.
func (c *Conversation) SameOrigin(other *Conversation) bool {
	switch {
	case c.Spec.PipelineRef != nil:
		return other.Spec.PipelineRef != nil && other.Spec.PipelineRef.Name == c.Spec.PipelineRef.Name
	case c.Spec.CoordinatorRef != nil:
		return other.Spec.CoordinatorRef != nil && other.Spec.CoordinatorRef.Name == c.Spec.CoordinatorRef.Name
	default:
		return false
	}
}

// +kubebuilder:object:root=true

// ConversationList contains a list of Conversation.
type ConversationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Conversation `json:"items"`
}

// ContextCheckpoint is one durable copy of a conversation's context.
type ContextCheckpoint struct {
	// At is when the copy completed.
	At metav1.Time `json:"at"`
	// Generation names the copy on the volume, so an operator recovering by
	// hand knows which directory to look in and a restore can fall back to an
	// earlier one.
	// +optional
	Generation string `json:"generation,omitempty"`
	// Quiesced reports whether this copy was taken at a WORK BOUNDARY, with
	// nothing inflight, or during a run.
	//
	// A mid-run copy is still worth taking — a long run is exactly what a crash
	// would otherwise lose in full — but it may contain a partially written
	// file. Labelling it is what lets a restore, and a person, tell a
	// known-consistent copy from a best-effort one instead of guessing.
	Quiesced bool `json:"quiesced"`
	// Bytes transferred by this checkpoint. Zero is meaningful: it means the
	// copy ran and found nothing changed.
	// +optional
	Bytes int64 `json:"bytes,omitempty"`
}
