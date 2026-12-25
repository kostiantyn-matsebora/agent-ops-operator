package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
)

// Accept is the ACCEPT step of /signal/inbound: validate the batch, look up the
// source, record the "signal received" receipt and apply the source's
// attributeFilters, then enqueue one ingest command per ADMITTED signal on
// in.signal. It answers no chat command and stores no Signal itself — the
// in.signal consumer (Ingest) does both, later, with the bus's own bounded
// retry and dead-letter record standing in for what used to be the adapter's
// at-least-once re-send on a lost 5xx.
type Accept struct {
	// Reader reads the SignalSource a batch names.
	Reader client.Reader
	// Namespace is the control namespace the SignalSource lives in.
	Namespace string
	Activity  *activity.Log
	// Ingest is the processor bound to the in.signal lane, with the ingest
	// command registered and keyed by source plus initiationId.
	Ingest *command.Processor
}

// maxSignalIDBytes bounds a signalId. It is opaque to the manager — compared
// for equality, never parsed — so the bound and the character class exist only
// to keep what is hashed into a name sane.
const maxSignalIDBytes = 256

// severityVocabulary names the four accepted values, verbatim, in the refusal
// a signal's unmapped severity gets.
const severityVocabulary = "critical, error, warning, info"

// errScopeOtherAdapter is what a token scoped to another adapter is told.
const errScopeOtherAdapter = "token is scoped to another channel type"

var validSeverities = map[string]bool{ //nolint:gochecknoglobals // the closed severity vocabulary, named once so the check and the refusal cannot drift
	string(agentopsv1alpha1.SeverityCritical): true,
	string(agentopsv1alpha1.SeverityError):    true,
	string(agentopsv1alpha1.SeverityWarning):  true,
	string(agentopsv1alpha1.SeverityInfo):     true,
}

// Handle accepts one batch. The refusal codes it returns are the contract's:
// invalid, unknown source, forbidden.
func (h *Accept) Handle(ctx context.Context, in contract.AcceptInbound) (contract.Accepted, error) {
	if msg := validateSignals(in.Signals); msg != "" {
		return contract.Accepted{}, refuse(cqrs.CodeInvalidCommand, msg)
	}
	source, err := h.source(ctx, in)
	if err != nil {
		return contract.Accepted{}, err
	}
	// Receipt is recorded before anything is enqueued: the hop that happened
	// is "this adapter handed the manager a signal", true whether the signal
	// is later claimed, suppressed by cooldown or dropped. The initiationId
	// in `detail` correlates it with the claim that follows.
	for i := range in.Signals {
		sig := &in.Signals[i]
		h.Activity.Emit(activity.Event{
			Kind:   activity.KindSignalReceived,
			From:   activity.Node(activity.NodeSignalAdapter, source.Spec.Adapter),
			To:     activity.Node(activity.NodeSignalSource, source.Name),
			Code:   orDefault(sig.Kind, domain.KindAlert),
			Detail: sig.InitiationID,
		})
	}
	admitted, filteredOut := partitionByAttributeFilters(source, in.Signals)
	if len(filteredOut) > 0 && logFiltered(source) {
		h.emitDropped(source, filteredOut, activity.CodeFiltered, contract.ReasonFiltered)
	}
	execs, err := h.post(ctx, source, admitted)
	if err != nil {
		return contract.Accepted{}, err
	}
	out := contract.Accepted{TaskIDs: make([]string, 0, len(execs)), Filtered: len(filteredOut) > 0}
	for _, e := range execs {
		out.InvocationID = e.InvocationID
		out.TaskIDs = append(out.TaskIDs, e.ID)
	}
	return out, nil
}

// refuse builds the refusal of an accept.
func refuse(code cqrs.ErrorCode, detail string) error {
	return &cqrs.Error{Code: code, Detail: detail}
}

// source resolves a SignalSource by name, enforcing the token scope.
func (h *Accept) source(ctx context.Context, in contract.AcceptInbound) (*agentopsv1alpha1.SignalSource, error) {
	var src agentopsv1alpha1.SignalSource
	if err := h.Reader.Get(ctx, types.NamespacedName{Namespace: h.Namespace, Name: in.Source}, &src); err != nil {
		return nil, refuse(cqrs.CodeNotFound, fmt.Sprintf("unknown signal source %q", in.Source))
	}
	if in.ScopeAdapter != "" && in.ScopeAdapter != src.Spec.Adapter {
		return nil, refuse(cqrs.CodeForbidden, errScopeOtherAdapter)
	}
	return &src, nil
}

// post enqueues one ingest command per admitted signal, ordered and keyed.
func (h *Accept) post(ctx context.Context, source *agentopsv1alpha1.SignalSource, admitted []contract.NormalizedSignal) ([]command.Execution, error) {
	cmds := make([]contract.IngestSignal, 0, len(admitted))
	for i := range admitted {
		sig := admitted[i]
		cmds = append(cmds, contract.IngestSignal{
			Source: source.Name, Signal: sig, CommandID: string(commandID(source.Name, &sig)),
		})
	}
	execs, err := command.PostBatchWithContext(h.Ingest, ctx, cmds)
	if err != nil {
		return nil, err
	}
	return execs, nil
}

// commandID is the Submit-level dedup key for one admitted signal: the
// signalId, scoped to its source — two sources naming the same signalId are
// unrelated messages. A signal with none carries no sender-given dedup key at
// all, so it gets a fresh commandID every accept: Submit-level dedup only ever
// suppresses a signalId redelivery, never a signalId-less one.
func commandID(sourceName string, sig *contract.NormalizedSignal) command.CommandID {
	if sig.SignalID != "" {
		return command.CommandID("ingest-signal:" + sourceName + ":" + sig.SignalID)
	}
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return command.CommandID("ingest-signal:" + hex.EncodeToString(buf[:]))
}

// IngestKey is the in.signal queue's ordering Key: source plus initiationId,
// NUL-separated so the two can never alias.
func IngestKey(c contract.IngestSignal) string {
	return c.Source + "\x00" + c.Signal.InitiationID
}

// emitDropped records one signal.dropped per signal a batch lost, carrying the
// reason. A drop is the event an operator most needs and the one a
// status-derived graph can never show: nothing changed, so there is nothing to
// infer from.
func (h *Accept) emitDropped(source *agentopsv1alpha1.SignalSource, signals []contract.NormalizedSignal, code, reason string) {
	for i := range signals {
		h.Activity.Emit(activity.Event{
			Kind:   activity.KindSignalDropped,
			From:   activity.Node(activity.NodeSignalSource, source.Name),
			Status: activity.StatusError,
			Code:   code,
			Detail: reason + " (" + signals[i].InitiationID + ")",
		})
	}
}

// validSignalID reports whether id is 1..maxSignalIDBytes of printable ASCII
// (0x21-0x7E), so without spaces or control characters.
func validSignalID(id string) bool {
	if id == "" || len(id) > maxSignalIDBytes {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// validateSignals returns the refusal for the first invalid signal, or "".
func validateSignals(sigs []contract.NormalizedSignal) string {
	for i := range sigs {
		if msg := validateSignal(&sigs[i]); msg != "" {
			return msg
		}
	}
	return ""
}

func validateSignal(sig *contract.NormalizedSignal) string {
	if sig.InitiationID == "" {
		return "every signal needs an initiationId"
	}
	if sig.SignalID != "" && !validSignalID(sig.SignalID) {
		return fmt.Sprintf("signalId must be 1 to %d bytes of printable ASCII without spaces", maxSignalIDBytes)
	}
	// Absent is unrated and always accepted; present and unmapped refuses the
	// WHOLE batch, before any signal in it is routed, claimed or recorded.
	if sig.Severity != "" && !validSeverities[sig.Severity] {
		return fmt.Sprintf("severity %q is not one of the accepted values: %s", sig.Severity, severityVocabulary)
	}
	return validateChatShape(sig)
}

// validateChatShape holds what a chat signal must carry and what only a chat
// signal may.
func validateChatShape(sig *contract.NormalizedSignal) string {
	// A chat signal names the surface it came from, or it is unanswerable.
	// Refuse it here rather than accept it and silently drop the reply.
	if sig.Kind == domain.KindChat && sig.Labels[agentopsv1alpha1.LabelChatChannel] == "" {
		return "a chat signal must carry the label " + agentopsv1alpha1.LabelChatChannel +
			" naming the Channel it arrived on — the reply has nowhere to go without it"
	}
	// conversationId: a non-string or empty value refuses the batch naming the
	// field, and it is accepted on a chat signal only — the smaller surface,
	// showing an adapter's mistake at once rather than silently ignoring it on
	// a kind that can never carry a reply.
	cid, err := sig.ConversationID()
	if err != nil {
		return err.Error()
	}
	if cid != "" && sig.Kind != domain.KindChat {
		return "conversationId is accepted only on a chat signal"
	}
	return ""
}

// partitionByAttributeFilters splits signals into admitted/filteredOut against
// source.Spec.AttributeFilters, evaluated against each signal's own Labels. An
// empty or absent filter list admits everything.
func partitionByAttributeFilters(source *agentopsv1alpha1.SignalSource, signals []contract.NormalizedSignal) (admitted, filteredOut []contract.NormalizedSignal) {
	if len(source.Spec.AttributeFilters) == 0 {
		return signals, nil
	}
	reqs := make([]domain.FilterRequirement, 0, len(source.Spec.AttributeFilters))
	for _, f := range source.Spec.AttributeFilters {
		reqs = append(reqs, domain.FilterRequirement{Key: f.Key, Operator: string(f.Operator), Values: f.Values})
	}
	// Compiled ONCE for the whole batch — every signal shares this source's one
	// requirement list.
	filter := domain.Compile(reqs)
	for i := range signals {
		if filter.Admits(signals[i].Labels) {
			admitted = append(admitted, signals[i])
		} else {
			filteredOut = append(filteredOut, signals[i])
		}
	}
	return admitted, filteredOut
}

// logFiltered reports whether a filtered-out signal still gets a
// signal.dropped record — true (the default) unless the source explicitly sets
// LogFiltered to false.
func logFiltered(source *agentopsv1alpha1.SignalSource) bool {
	return source.Spec.LogFiltered == nil || *source.Spec.LogFiltered
}
