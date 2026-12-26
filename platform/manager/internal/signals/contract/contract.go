// Package contract is what the signals module accepts and answers: the
// commands its reconcilers send, the commands a signal's life is made of —
// accepting a batch at the door, ingesting one signal from the in.signal
// queue — and their results. It is the only package another module imports,
// and it carries plain data — no CRD type, no client (manager-modulith
// design D4).
package contract

import (
	"encoding/json"
	"errors"
	"time"
)

// ReconcileSignal runs one consumer pass over one Signal by its key: the
// housekeeping (expiry, cap, retry deadline), then, in arrival order within
// its conversation, the routing.
type ReconcileSignal struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileSignalSource sets Served and Wired on one SignalSource by its key,
// or releases the signals, cooldown window and counters of one that is gone.
type ReconcileSignalSource struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileSignalAdapter renders the workload of one SignalAdapter by its key.
type ReconcileSignalAdapter struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileResult is what a reconcile command answers: when to look again. The
// zero value is "done until something changes".
type ReconcileResult struct {
	RequeueAfter time.Duration `json:"requeueAfter,omitempty"`
}

// NormalizedSignal is one signal in the contract's normalized shape: what a
// signal adapter posts to /signal/inbound.
type NormalizedSignal struct {
	// InitiationID is the sender-minted correlation id, REQUIRED on every
	// signal. Cooldown keys on it, and equality routing matches it against an
	// open conversation's own correlation id.
	InitiationID string `json:"initiationId"`
	// SignalID is the sender's OPTIONAL id for this one MESSAGE, stable across
	// every re-send of it. When present it names the stored Signal, so a
	// re-send is deduplicated without a lookup.
	SignalID string `json:"signalId,omitempty"`
	// ConversationIDRaw carries the OPTIONAL conversationId field's raw JSON: a
	// reply's `chat` signal addresses an existing conversation by its own ID.
	// Kept raw so a non-string value is a NAMED refusal rather than the
	// generic "invalid JSON" the whole batch's decode would fail with. Call
	// ConversationID to resolve it.
	ConversationIDRaw json.RawMessage `json:"conversationId,omitempty"`
	// Labels are attribution only — stored as provenance and rendered on
	// signal cards. They feed no grouping decision.
	Labels map[string]string `json:"labels,omitempty"`
	// Title overrides the conversation title when this signal opens one.
	Title string `json:"title,omitempty"`
	// Payload is the raw signal content handed to the agent.
	Payload string `json:"payload,omitempty"`
	// Kind selects the input lane: "alert" (default), "job", "task" or "chat".
	Kind string `json:"kind,omitempty"`
	// Severity is the signal's own optional urgency rating.
	Severity string `json:"severity,omitempty"`
	// Reader is the OPAQUE key of the person who sent this — a salted hash the
	// originating surface computed, never an identity.
	Reader string `json:"reader,omitempty"`
}

// ConversationID resolves ConversationIDRaw: absent or JSON null means
// UNADDRESSED ("", nil). A non-string or empty-string value is invalid and
// returns an error naming the field.
func (sig *NormalizedSignal) ConversationID() (id string, err error) {
	raw := sig.ConversationIDRaw
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if err := json.Unmarshal(raw, &id); err != nil {
		return "", errors.New("conversationId must be a string")
	}
	if id == "" {
		return "", errors.New("conversationId must not be an empty string")
	}
	return id, nil
}

// AcceptInbound is a batch a signal adapter posted to /signal/inbound: the
// source's name and its signals. ScopeAdapter is the adapter the caller's
// token is scoped to, empty for the master token.
type AcceptInbound struct {
	Source       string             `json:"source"`
	Signals      []NormalizedSignal `json:"signals"`
	ScopeAdapter string             `json:"scopeAdapter,omitempty"`
}

// Accepted answers an AcceptInbound: the batch was validated, the signals the
// source's filters admit were queued, and the rest recorded as dropped.
type Accepted struct {
	InvocationID string   `json:"invocationId"`
	TaskIDs      []string `json:"taskIds"`
	// Filtered is true when any signal failed the source's attributeFilters.
	Filtered bool `json:"filtered,omitempty"`
}

// An AcceptInbound is refused with the command library's own codes: a
// malformed batch or an invalid signal is invalid_command, a source nothing
// holds is not_found, and a token scoped to another adapter is forbidden. The
// refusal's detail is the message the caller is shown.

// ReasonFiltered is the drop reason reported on the batch response whenever
// any signal failed the source's attributeFilters.
const ReasonFiltered = "signal failed the source's attributeFilters — signal(s) dropped"

// IngestSignal is the in.signal queue's one command: one normalized signal
// exactly as the request received it, plus the name of the SignalSource it
// arrived on. The handler re-reads the source fresh by this name.
type IngestSignal struct {
	Source string           `json:"source"`
	Signal NormalizedSignal `json:"signal"`
	// CommandID is the submission's own identity: the dedup key, and the name a
	// signalId-less signal is stored under, stable across every attempt of the
	// one submission.
	CommandID string `json:"commandId"`
}

// IdempotencyKey is the Submit-level dedup key.
func (c IngestSignal) IdempotencyKey() string { return c.CommandID }

// Ingested answers an IngestSignal.
type Ingested struct{}

// ConditionWired answers "does any Ready Pipeline or Coordinator claim this
// source" — the diagnosis for signals being dropped. It is the condition type
// the SignalSource carries.
const ConditionWired = "Wired"

// LeaderLeaseName is the controller-runtime leader-election Lease this manager
// holds (main.go's LeaderElectionID). Its holderIdentity is the string a
// terminal Signal records as status.consumedBy.
const LeaderLeaseName = "agentops-manager.agentops.dev"
