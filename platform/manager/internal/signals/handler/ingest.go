package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channels "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
)

// Ingest is the in.signal queue's handler: the PROCESS half of what
// /signal/inbound used to do inline, running on whichever replica next claims
// the task — never gated on leader election. It answers an in-place chat
// command, delivers an addressed reply, or stores the Signal for the
// consumer's routing pass.
//
// An unreadable payload is command.CodeInvalidCommand (the processor's own
// Dispatch refuses it, a producer bug, never worth retrying); a SignalSource
// gone by the time this runs is command.CodeNotFound, also terminal —
// retrying would fail identically.
type Ingest struct {
	// Reader reads the SignalSource a task names.
	Reader client.Reader
	// Namespace is the control namespace the SignalSource lives in.
	Namespace string
	// Signals is where the admitted signals are stored.
	Signals  state.Expiring[store.SignalRecord]
	Activity *activity.Log
	Peers    Peers
}

// Handle ingests one signal.
func (h *Ingest) Handle(ctx context.Context, p contract.IngestSignal) (contract.Ingested, error) {
	if p.CommandID == "" {
		return contract.Ingested{}, consumer.WithCode(command.CodeInvalidCommand,
			errors.New("ingest-signal command carries no commandId: a hand-built payload, never a real producer"))
	}
	taskID := ingestTaskID(ctx, &p)
	source, err := h.source(ctx, &p, taskID)
	if err != nil {
		return contract.Ingested{}, err
	}
	// An ADDRESSED chat signal (conversationId set) is a reply: it bypasses the
	// claim/admit/route machinery entirely — no Pipeline, no Ready check, no
	// cooldown, no backlog check.
	cid, err := p.Signal.ConversationID()
	if err != nil {
		// Already refused at accept; reachable only from a hand-built task
		// payload, never a real adapter.
		return contract.Ingested{}, consumer.WithCode(command.CodeInvalidCommand,
			fmt.Errorf("ingest-signal task %s: %w", taskID, err))
	}
	if cid != "" {
		return contract.Ingested{}, h.reply(ctx, source, &p.Signal, cid, taskID)
	}
	answered, err := h.answerInPlace(ctx, &p.Signal)
	if err != nil || answered {
		return contract.Ingested{}, err // answered in place: nothing to store
	}
	return contract.Ingested{}, h.publishOne(ctx, source, &p.Signal, taskID)
}

// ingestTaskID is the id naming a signalId-less Signal idempotently. The
// task's own UID is stable across every attempt of its one submission, and the
// payload's CommandID is the fallback for a hand-built command run outside a
// claimed task.
func ingestTaskID(ctx context.Context, p *contract.IngestSignal) string {
	if inv, ok := cqrs.InvocationFrom(ctx); ok && inv.UID != "" {
		return inv.UID
	}
	return p.CommandID
}

// source reads the SignalSource an ingest task names. One gone by the time the
// task runs is terminal: retrying would fail identically.
func (h *Ingest) source(ctx context.Context, p *contract.IngestSignal, taskID string) (*agentopsv1alpha1.SignalSource, error) {
	var source agentopsv1alpha1.SignalSource
	if err := h.Reader.Get(ctx, types.NamespacedName{Namespace: h.Namespace, Name: p.Source}, &source); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, consumer.WithCode(command.CodeNotFound,
				fmt.Errorf("ingest-signal task %s: signal source %q: %w", taskID, p.Source, err))
		}
		// Unparsed: Fail's own ParseErrorCode fallback -> internal, retried.
		return nil, fmt.Errorf("ingest-signal task %s: get signal source %q: %w", taskID, p.Source, err)
	}
	return &source, nil
}

// answerInPlace answers, in place, a chat COMMAND whose whole result is a
// reply — the listing, a bare /<pipeline> asking for its task, /close and /exit
// on a general surface. They open and continue nothing, so they are not
// messages to queue and no Signal is stored for them. It reports whether the
// signal needs no storing: answered, or aimed at a surface nothing can answer
// on.
func (h *Ingest) answerInPlace(ctx context.Context, sig *contract.NormalizedSignal) (bool, error) {
	if sig.Kind != domain.KindChat {
		return false, nil
	}
	res, err := h.Peers.Answer(ctx, channels.AnswerCommand{
		Channel: sig.Labels[agentopsv1alpha1.LabelChatChannel],
		Text:    strings.TrimSpace(sig.Payload),
		Sender:  sig.Labels[agentopsv1alpha1.LabelChatSender],
		Message: sig.Labels[agentopsv1alpha1.LabelChatMessage],
		Reader:  sig.Reader,
	})
	if err != nil {
		return false, err
	}
	return res.Outcome != channels.OutcomeNotACommand, nil
}

// publishOne stores one Signal. A signal carrying a signalId is created under
// its deterministic name, and a create answered AlreadyExists IS the
// duplicate: nothing is stored or changed, it still counts as acknowledged,
// and an activity event records it. A signal with none is named from taskUID
// rather than a clock and a random suffix, so a redelivery of the SAME task (a
// lease lapse, a retried handler) derives the same name and is deduplicated
// too. Publication stays lookup-free either way.
func (h *Ingest) publishOne(ctx context.Context, source *agentopsv1alpha1.SignalSource, in *contract.NormalizedSignal, taskUID string) error {
	name := signalName(source.Name, in, taskUID)
	// SourceID lets the store link the signal to its source (the kube backend
	// turns it into the controller owner reference); the manager does not
	// depend on that link, it releases a deleted source's signals itself.
	_, _, err := h.Signals.Create(ctx, state.Key(name), h.record(source, in))
	switch {
	case err == nil:
		log.FromContext(ctx).Info("signal stored", "signal", name, "source", source.Name)
		return nil
	case errors.Is(err, state.ErrAlreadyExists):
		h.Activity.Emit(activity.Event{
			Kind:   activity.KindSignalDropped,
			From:   activity.Node(activity.NodeSignalSource, source.Name),
			Status: activity.StatusOK,
			Code:   activity.CodeDuplicate,
			Detail: "re-send of an already stored message (" + in.InitiationID + ")",
		})
		return nil
	default:
		// Never settled: the task fails and is retried, exactly as the
		// request's own 5xx used to make the adapter re-send.
		return fmt.Errorf("store signal for %q: %w", in.InitiationID, err)
	}
}

// record is the Signal a normalized signal is stored as, still Pending.
func (h *Ingest) record(source *agentopsv1alpha1.SignalSource, in *contract.NormalizedSignal) store.SignalRecord {
	return store.SignalRecord{
		SourceID:     string(source.UID),
		SourceRef:    source.Name,
		Adapter:      source.Spec.Adapter,
		InitiationID: in.InitiationID,
		SignalID:     in.SignalID,
		Kind:         in.Kind,
		Title:        in.Title,
		Severity:     in.Severity,
		Labels:       boundedLabels(in.Labels),
		Reader:       in.Reader,
		Payload:      in.Payload,
	}
}

// signalName names a stored Signal: from the sender's signalId, scoped to its
// source, when it gave one, else from the task.
func signalName(source string, in *contract.NormalizedSignal, taskUID string) string {
	if in.SignalID != "" {
		return agentopsv1alpha1.SignalNameFor(source, in.SignalID)
	}
	return SignalNameFromTask(taskUID)
}

// signalTaskNameHexLen matches v1alpha1.SignalNameFor's own hex length (128
// bits of the digest) — unexported there, so stated again here rather than
// reached for across the package boundary.
const signalTaskNameHexLen = 32

// SignalNameFromTask names a Signal with no sender-given signalId: sig-<first
// 32 hex of sha256(task UID)>. A task's UID is stable across every attempt of
// its one submission, so a lease-lapse redelivery or a retried handler derives
// the SAME name and Create's AlreadyExists becomes the deduplication for this
// case too. Time-ordered sort is lost for these Signals; the consumer's
// arrival order (creationTimestamp, then name) tolerates it.
func SignalNameFromTask(taskUID string) string {
	sum := sha256.Sum256([]byte(taskUID))
	return agentopsv1alpha1.SignalNamePrefix + hex.EncodeToString(sum[:])[:signalTaskNameHexLen]
}

// reservedLabelPrefix marks the labels the manager itself reads.
const reservedLabelPrefix = "agentops.dev/"

// boundedLabels copies a signal's labels for durable storage, capped.
//
// Sorted before truncation, so which labels survive is DETERMINISTIC — a
// conversation that kept a different subset on each write would make its own
// card unstable, and two adapters sending the same map would disagree.
func boundedLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	// The reserved agentops.dev/* labels sort first, so a signal carrying many
	// labels can never lose the one naming its originating surface — the
	// consumer needs it to answer.
	sort.Slice(keys, func(i, j int) bool {
		ri, rj := strings.HasPrefix(keys[i], reservedLabelPrefix), strings.HasPrefix(keys[j], reservedLabelPrefix)
		if ri != rj {
			return ri
		}
		return keys[i] < keys[j]
	})
	if len(keys) > agentopsv1alpha1.MaxSignalLabels {
		keys = keys[:agentopsv1alpha1.MaxSignalLabels]
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = in[k]
	}
	return out
}

// reply is the addressed-reply branch: a chat signal carrying conversationId
// addresses an EXISTING conversation by a plain lookup. The conversations
// module applies the contract's validation steps and delivers; this records
// the outcome as a Signal, the audit trail every refused step owes.
func (h *Ingest) reply(ctx context.Context, source *agentopsv1alpha1.SignalSource, sig *contract.NormalizedSignal, conversationID, taskUID string) error {
	res, err := h.Peers.Reply(ctx, conversations.DeliverReply{
		ConversationID: conversationID,
		InitiationID:   sig.InitiationID,
		Channel:        sig.Labels[agentopsv1alpha1.LabelChatChannel],
		Payload:        sig.Payload,
		Sender:         sig.Labels[agentopsv1alpha1.LabelChatSender],
	})
	if err != nil {
		return err
	}
	if res.Reason != "" {
		return h.recordReplyDrop(ctx, source, sig, taskUID, res.Reason)
	}
	// The reply entered through THIS source and bypassed the claim, so no
	// signal.claimed ever draws its hop: record the one it took, source ->
	// conversation, or the source reads as idle while it carries every reply.
	h.Activity.Emit(activity.Event{
		Kind:         activity.KindSignalReplied,
		From:         activity.Node(activity.NodeSignalSource, source.Name),
		To:           activity.Node(activity.NodeConversation, res.Conversation),
		Conversation: res.Conversation,
		Code:         orDefault(sig.Kind, domain.KindChat),
		Detail:       sig.InitiationID,
	})
	if res.Performed {
		// A typed /close or /exit opens and continues nothing, so it is not a
		// message to queue and no Signal is stored for it.
		return nil
	}
	return h.recordReplySignal(ctx, source, sig, taskUID, replyOutcome{Phase: phase.Routed})
}

// recordReplySignal stores one Signal for a reply, in its FINAL phase —
// unlike an unaddressed signal, a reply's whole outcome is already decided by
// the time this runs, so there is no separate routing pass left to write it
// Pending for. Named exactly as publishOne names an unaddressed one, so the two
// schemes never collide and a redelivery of this same task dedupes the same
// way (AlreadyExists).
// replyOutcome is the phase a reply Signal is stored in, and why.
type replyOutcome struct{ Phase, Reason string }

func (h *Ingest) recordReplySignal(ctx context.Context, source *agentopsv1alpha1.SignalSource, in *contract.NormalizedSignal, taskUID string, out replyOutcome) error {
	rec := h.record(source, in)
	rec.Phase, rec.Reason = out.Phase, out.Reason
	_, _, err := h.Signals.Create(ctx, state.Key(signalName(source.Name, in, taskUID)), rec)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, state.ErrAlreadyExists):
		return nil // already recorded by an earlier attempt of this same task
	default:
		return fmt.Errorf("store reply signal for %q: %w", in.InitiationID, err)
	}
}

// recordReplyDrop stores the Signal dropped with reason.
func (h *Ingest) recordReplyDrop(ctx context.Context, source *agentopsv1alpha1.SignalSource, in *contract.NormalizedSignal, taskUID, reason string) error {
	if err := h.recordReplySignal(ctx, source, in, taskUID, replyOutcome{Phase: phase.Dropped, Reason: reason}); err != nil {
		return err
	}
	log.FromContext(ctx).Info("reply signal dropped", "source", source.Name, "reason", reason, "initiationId", in.InitiationID)
	return nil
}

// orDefault fills an empty string with a fallback (telemetry labelling only).
func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
