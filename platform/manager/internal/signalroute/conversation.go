package signalroute

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	conversationscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namewords"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
)

// The signal-kind vocabulary, duplicated from internal/httpapi's own
// KindChat/KindTask/KindJob/KindAlert — this package is imported BY
// internal/httpapi (D-3's shared routing path), so it cannot import back.
// SignalSpec.Kind's own comment names this the same closed vocabulary,
// unenforced by either's CRD schema.
const (
	kindChat  = "chat"
	kindTask  = "task"
	kindJob   = "job"
	kindAlert = "alert"
)

// oneShot mirrors internal/httpapi's own oneShot: a one-shot signal's
// payload IS the request, so it makes the title; a recurring-subject one
// (alert, job) keeps the source's name instead.
func oneShot(kind string) bool { return kind == kindChat || kind == kindTask }

// routeOneClaimant attempts one claimant's own routing workflow for sig:
// reuse an open conversation it already originated whose correlationId
// equals the signal's initiationId, or create one, then append the message.
// The outcome is refused-full when the create was refused because the pending
// backlog is full — the caller leaves that claimant Routing (design D-13).
//
// Idempotent end to end: the lookup reads the API server, so a conversation a
// crashed pass created is found, and the input is written under a name
// derived from the Signal and claimant, so a repeated pass appends nothing
// twice (design D-5).
func routeOneClaimant(ctx context.Context, deps Deps, claimant chat.Claimant, sig *signalstore.SignalRecord) (conversation, outcome string, err error) {
	conv, err := findReusableConversation(ctx, deps.Conversations, claimant, sig.InitiationID)
	if err != nil {
		return "", "", err
	}

	inputType := inputTypeForKind(sig.Kind)
	outcome = conversationscontract.OutcomeReused
	if conv == nil {
		full, err := BacklogFull(ctx, deps.Conversations, deps.MaxQueued)
		if err != nil {
			return "", "", err
		}
		if full {
			return "", conversationscontract.OutcomeRefusedFull, nil
		}
		conv, err = createConversation(ctx, deps, claimant, sig)
		if err != nil {
			return "", "", err
		}
		outcome = conversationscontract.OutcomeCreated
	} else if conv.ContextID() != "" {
		inputType = state.InputRecurrence // same problem/job, resume with context
	}

	if err := appendInput(ctx, deps, inputDelivery{claimant: claimant, conv: conv, sig: sig, inputType: inputType}); err != nil {
		return "", "", err
	}
	return conv.Name, outcome, nil
}

// messageOf is the text routed to the agent: the signal's payload verbatim,
// or — for an addressed chat message — the task after `/<name> `.
func messageOf(sig *signalstore.SignalRecord) (text string, addressed bool) {
	if _, task, ok := AddressedTarget(sig); ok {
		return task, true
	}
	return sig.Payload, false
}

// findReusableConversation returns the OPEN conversation, originated by this
// claimant, whose correlationId equals initiationID — pure equality, served
// by the store's correlationId index. The store reads its source of truth
// directly (never a cache): a pass repeated after a crash between create and
// the status write must find the conversation it just made.
func findReusableConversation(ctx context.Context, conversations state.Collection[state.ConversationRecord], claimant chat.Claimant, initiationID string) (*state.ConversationRecord, error) {
	list, err := conversations.List(ctx, state.ByCorrelationID, initiationID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		conv := &list[i]
		if conv.Phase == state.PhaseClosed {
			continue
		}
		if reusableBy(conv, claimant) {
			return conv, nil
		}
	}
	return nil, nil
}

// reusableBy reports whether an existing conversation may absorb an input
// from this claimant — the provenance half of equality routing, on top of
// the id match the caller already made.
func reusableBy(c *state.ConversationRecord, claimant chat.Claimant) bool {
	if c.PipelineRef != "" {
		return claimant.ClaimantKind() == chat.ClaimantPipeline && c.PipelineRef == claimant.GetName()
	}
	if c.CoordinatorRef != "" {
		return claimant.ClaimantKind() == chat.ClaimantCoordinator && c.CoordinatorRef == claimant.GetName()
	}
	return false
}

// inputTypeForKind is the input lane for a freshly admitted signal — base
// kind for new work. Recurrence is layered on top by the caller once a
// session already exists.
func inputTypeForKind(kind string) string {
	switch kind {
	case kindJob:
		return state.InputJob
	case kindChat, kindTask:
		return state.InputTask
	default:
		return state.InputAlert
	}
}

// nameKindForSignal is the name word AllocateName's "<kind>-<words>" base
// uses — follows the signal's own Kind, not the input lane, so chat and
// task (which share the task lane) are still told apart at a glance in
// `kubectl get`.
func nameKindForSignal(kind string) string {
	switch kind {
	case kindJob:
		return "job"
	case kindChat:
		return "chat"
	case kindTask:
		return "task"
	default:
		return "alert"
	}
}

// titleForSignal picks the conversation title: the signal's own Title if it
// set one, else — for a one-shot kind, whose payload IS the request — a
// title derived from it, else the source's own name.
func titleForSignal(sourceName string, sig *signalstore.SignalRecord) string {
	if sig.Title != "" {
		return sig.Title
	}
	if oneShot(sig.Kind) {
		icon := "💬"
		if sig.Kind == kindTask {
			icon = "🛠"
		}
		text, _ := messageOf(sig)
		if title := titleFromText(icon, text); title != "" {
			return title
		}
	}
	return "🔍 " + sourceName
}

// titleFromText renders a conversation title from the request itself,
// mirroring internal/httpapi's own helper of the same name/shape.
func titleFromText(icon, text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	return agentopsv1alpha1.BoundConversationTitle(icon + " " + strings.Join(fields, " "))
}

// wordsForSignal is the conversation NAME's word source, falling back to
// the source's own name — a required Kubernetes field, so always present —
// when the title itself carries no word namewords.Words can extract.
func wordsForSignal(sourceName, title string) string {
	if words := namewords.Words(title); words != "" {
		return words
	}
	return namewords.Words(sourceName)
}

// createConversation opens a new conversation adopting sig's initiationId
// as its own correlationId, resolving the claimant's capability and
// execution wiring ONCE. Returns nil, nil only when the backlog is full is
// checked by the caller — this function is never asked to create while
// full.
func createConversation(ctx context.Context, deps Deps, claimant chat.Claimant, sig *signalstore.SignalRecord) (*state.ConversationRecord, error) {
	sourceName := sig.SourceRef

	title := titleForSignal(sourceName, sig)
	capability, err := dispatch.ResolveCapability(ctx, deps.Reader, claimant)
	if err != nil {
		return nil, fmt.Errorf("%s: resolve capability: %w", claimant.GetName(), err)
	}
	snap := runtimepod.SnapshotFor(ctx, deps.Reader, deps.Namespace, claimant.GetName(), capability, deps.Runtime)
	// The repository list, agent file and working directory are resolved and
	// snapshotted ONCE, here, like every other field SnapshotFor returns
	// (multi-repo-workspace design D2) — every later pod build reads this
	// Conversation's own copy, never the Pipeline/Coordinator's capability or
	// its profile again.
	repos := dispatch.ResolveRepositories(ctx, deps.Reader, deps.Namespace, capability)
	conv := &state.ConversationRecord{
		ProfileRef:         capability.ProfileName(),
		ChannelRefs:        append([]state.Ref{}, claimant.BoundChannelRefs()...),
		Toolsets:           dispatch.ToolsetBindingOf(capability.Toolsets),
		MCPConfigs:         dispatch.ToolingBindingOf(capability.MCPConfigs),
		RuntimeRef:         snap.RuntimeRef,
		ServiceAccountName: snap.ServiceAccountName,
		ContextClaimName:   snap.ContextClaimName,
		WorkspaceClaimName: snap.WorkspaceClaimName,
		Repositories:       dispatch.RepositoriesOf(repos.Repositories),
		AgentFile:          dispatch.AgentFileOf(repos.AgentFile),
		WorkingDir:         repos.WorkingDir,
		TurnLimit:          capability.MaxTurnsPerRun,
		Signal: &state.SignalProvenance{
			SourceRef: sourceName,
			Labels:    sig.Labels,
			Severity:  sig.Severity,
		},
		Title:         title,
		CorrelationID: sig.InitiationID,
	}
	// An addressed conversation binds the addressing channel too, so the
	// answer comes back to where the person is looking.
	if _, addressed := messageOf(sig); addressed {
		conv.ChannelRefs = withChannel(conv.ChannelRefs, sig.Labels[agentopsv1alpha1.LabelChatChannel])
	}
	nodeKind := activity.NodePipeline
	if claimant.ClaimantKind() == chat.ClaimantCoordinator {
		nodeKind = activity.NodeCoordinator
		conv.CoordinatorRef = claimant.GetName()
		conv.EscalationChannelRefs = claimant.EscalationChannelRefs()
	} else {
		conv.PipelineRef = claimant.GetName()
	}
	conv.OriginReader = originReaderOf(sig)
	// A Coordinator-rooted conversation's own resource ceiling is STATUS, and
	// a record carries spec and status alike, so it rides the one Create.
	if budget := claimant.SnapshotBudget(); budget != nil {
		conv.Budget = budget
	}
	if _, err := namewords.AllocateName(ctx, deps.Conversations,
		nameKindForSignal(sig.Kind), wordsForSignal(sourceName, title), conv); err != nil {
		return nil, err
	}
	deps.Activity.Emit(activity.Event{
		Kind:     activity.KindConversationCreated,
		From:     activity.Node(nodeKind, claimant.GetName()),
		To:       activity.Node(activity.NodeConversation, conv.Name),
		Pipeline: claimant.GetName(), Conversation: conv.Name,
		Detail: conv.Title,
	})
	return conv, nil
}

// withChannel adds a channel ref unless it is already bound.
func withChannel(refs []state.Ref, name string) []state.Ref {
	if name == "" {
		return refs
	}
	for _, r := range refs {
		if r == name {
			return refs
		}
	}
	return append(refs, name)
}

// InputName is the name of the ConversationInput carrying sig's message to one
// claimant — derived deterministically from the Signal and the claimant, so a
// repeated pass finds the delivery it already made rather than making
// another. Pipeline and Coordinator share a namespace and may share a name,
// hence the kind letter.
func InputName(sigName string, ref signalstore.SignalClaimant) string {
	kind := "p"
	if ref.Kind == phase.ClaimantKindCoordinator {
		kind = "c"
	}
	return sigName + "-" + kind + "-" + ref.Name
}

// inputDelivered reports whether the conversation already carries the named
// input: waiting on its input queue (or its legacy record inputs), or — once a
// run consumed it and the queue let it go — cited by a run's recorded inputs.
// The blob itself is deleted when the input is settled, so its absence proves
// nothing.
func inputDelivered(ctx context.Context, deps Deps, conv *state.ConversationRecord, blobKey string) (bool, error) {
	queued, err := queuedInput(ctx, deps, conv, blobKey)
	if err != nil || queued {
		return queued, err
	}
	recorded, err := deps.Runs.List(ctx, state.Key(conv.Name))
	if err != nil {
		return false, err
	}
	for r := range recorded {
		for i := range recorded[r].Inputs {
			if recorded[r].Inputs[i].PayloadRef == state.Key(blobKey) {
				return true, nil
			}
		}
	}
	return false, nil
}

// queuedInput reports whether the conversation still holds the named blob as an
// input nobody has consumed: on its input queue, or on its record.
func queuedInput(ctx context.Context, deps Deps, conv *state.ConversationRecord, blobKey string) (bool, error) {
	for i := range conv.Inputs {
		if conv.Inputs[i].PayloadRef == state.Key(blobKey) {
			return true, nil
		}
	}
	waiting, err := deps.Inputs.Waiting(ctx, conv.Name)
	if err != nil {
		return false, err
	}
	for i := range waiting {
		if waiting[i].Item.PayloadRef == state.Key(blobKey) {
			return true, nil
		}
	}
	return false, nil
}

// originReaderOf is the reader a read mark is owed to: only a person on a chat
// surface has one — an alert has no reader, and a machine posting a task is not
// owed a read mark.
func originReaderOf(sig *signalstore.SignalRecord) *state.OriginReader {
	if sig.Kind != kindChat || sig.Reader == "" {
		return nil
	}
	ch := sig.Labels[agentopsv1alpha1.LabelChatChannel]
	if ch == "" {
		return nil
	}
	return &state.OriginReader{Channel: ch, Key: sig.Reader}
}

// inputDelivery is one message to queue: whose it is, where it goes and which
// kind of input it is.
type inputDelivery struct {
	claimant  chat.Claimant
	conv      *state.ConversationRecord
	sig       *signalstore.SignalRecord
	inputType string
}

// appendInput records sig's message as a blob under its derived name and
// queues it on the conversation. A delivery that already happened (an earlier
// pass of the same Signal and claimant) is left alone: the blob key is the
// command id, so the queue's own dedup is what makes a second pass leave one
// input.
func appendInput(ctx context.Context, deps Deps, in inputDelivery) error {
	claimant, conv, sig, inputType := in.claimant, in.conv, in.sig, in.inputType
	sourceName := sig.SourceRef
	ciName := InputName(sig.Name, claimantRef(claimant))
	text, _ := messageOf(sig)

	fresh, _, err := deps.Conversations.Get(ctx, state.Key(conv.Name))
	if err != nil {
		return err
	}
	delivered, err := inputDelivered(ctx, deps, &fresh, ciName)
	if err != nil || delivered {
		return err
	}
	// Written only now that the queue is known not to carry it, and an
	// existing blob under the name is the same delivery's earlier half.
	if err := deps.Blobs.Put(ctx, state.Key(ciName), state.Blob{
		ConversationName: conv.Name,
		Type:             inputType,
		Payload:          text,
		Labels:           sig.Labels,
		Severity:         sig.Severity,
	}); err != nil {
		return err
	}
	item := state.InputItem{
		ID:         "in-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		Type:       inputType,
		PayloadRef: state.Key(ciName),
		Origin: &state.InputOrigin{
			Kind: state.OriginSignal, Name: sourceName,
			SignalKind: orDefault(sig.Kind, kindAlert),
		},
		ReceivedAt: time.Now(),
	}
	queued, err := queueInput(ctx, deps, conv.Name, ciName, item)
	if err != nil {
		return fmt.Errorf("append input to %s: %w", conv.Name, err)
	}
	if !queued {
		return nil
	}
	deps.Activity.Emit(activity.Event{
		Kind:     activity.KindInputQueued,
		From:     activity.Node(activity.NodeSignalSource, sourceName),
		To:       activity.Node(activity.NodeConversation, conv.Name),
		Pipeline: claimant.GetName(), Conversation: conv.Name, InputID: item.ID,
		Code: inputType, Detail: sourceName,
	})
	return nil
}

// queueInput delivers item to the conversation, under commandID, and reports
// whether this call queued it. The initial signal and every recurrence are root
// inputs: each opens a fresh budget window, in the one record write beside the
// submit.
func queueInput(ctx context.Context, deps Deps, conv, commandID string, item state.InputItem) (bool, error) {
	if deps.Inputs != nil {
		return true, deps.Inputs.Submit(ctx, conv, commandID, item, func(rec *state.ConversationRecord) {
			if rec.Budget != nil {
				rec.Budget.ResetForInput(time.Now(), rec.CreatedAt)
			}
		})
	}
	queued := false
	_, err := state.Mutate(ctx, deps.Conversations, state.Key(conv), func(rec *state.ConversationRecord) error {
		queued = false
		for i := range rec.Inputs {
			if rec.Inputs[i].PayloadRef == item.PayloadRef {
				return nil
			}
		}
		rec.Inputs = append(rec.Inputs, item)
		queued = true
		if rec.Budget != nil {
			rec.Budget.ResetForInput(time.Now(), rec.CreatedAt)
		}
		return nil
	})
	return queued, err
}

// orDefault fills an empty string with a fallback, mirroring
// internal/httpapi's own helper of the same name.
func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// claimantRef renders a chat.Claimant as the snapshot entry a record keeps —
// the two ClaimantKind vocabularies differ in case (chat's is lowercase, the
// record's is capitalized).
func claimantRef(c chat.Claimant) signalstore.SignalClaimant {
	kind := phase.ClaimantKindPipeline
	if c.ClaimantKind() == chat.ClaimantCoordinator {
		kind = phase.ClaimantKindCoordinator
	}
	return signalstore.SignalClaimant{Kind: kind, Name: c.GetName(), State: phase.ClaimantRouting}
}
