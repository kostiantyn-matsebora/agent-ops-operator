package handler

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	wiringcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/namewords"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/capspec"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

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
		return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	for _, ref := range conv.ChannelRefs {
		var ch agentopsv1alpha1.Channel
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &ch); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("cannot reopen %s: Channel %q no longer exists", conv.Name, ref)
			}
			return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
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
func (r *Router) boundChannels(origin claimants.Claimant, ch *agentopsv1alpha1.Channel) []state.Ref {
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
	choices := make([]channelscontract.Choice, 0, len(entries))
	for _, e := range entries {
		line := "• `/" + e.Name + "`"
		if e.Profile != "" {
			line += " — " + e.Profile
		}
		lines = append(lines, line)
		choices = append(choices, channelscontract.Choice{Label: e.Name, Command: "/" + e.Name})
	}
	sort.Strings(lines)
	// Both thread commands are named TOGETHER, with the difference spelled
	// out. Two commands one word apart, one of which archives a thread, are
	// exactly the pair nobody should have to guess between.
	msg := channelscontract.Notice("🤖 **Pipelines**\n" + strings.Join(lines, "\n") +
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
// existed. Returns a nil claimants.Claimant, not an error, when neither exists.
func (r *Router) resolveClaimant(ctx context.Context, name string) (claimants.Claimant, error) {
	return claimants.ResolveClaimant(ctx, r.Reader, r.Namespaces.Control, name)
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
func (r *Router) HandleCommand(ctx context.Context, ch *agentopsv1alpha1.Channel, cmd wiringcontract.Addressing, from Speaker) error {
	if channelscontract.IsListCommand(cmd.Pipeline) {
		return r.handleListPipelines(ctx, ch)
	}
	if notice, isThreadOnly := threadOnlyCommandNotice(cmd.Pipeline); isThreadOnly {
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, notice)
		return nil
	}
	claimant, err := r.resolveClaimant(ctx, cmd.Pipeline)
	if err != nil {
		return err
	}
	if claimant == nil {
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, channelscontract.Warn(fmt.Sprintf(
			"⚠️ Unknown pipeline or coordinator **%s** — see `/%s`.", cmd.Pipeline, ListCommand)))
		return nil
	}
	if cmd.Rest == "" {
		r.Ops.EnqueueMessage(ctx, ch, nil, nil, taskPrompt(cmd.Pipeline, from.MessageID))
		return nil
	}
	capability, err := capspec.ResolveCapability(ctx, r.Reader, claimant)
	if err != nil {
		return fmt.Errorf("%s: resolve capability: %w", claimant.GetName(), err)
	}
	_, err = r.CreateTaskConversation(ctx, ch, cmd.Rest, from.Sender, from.Reader, claimant, capability)
	return err
}

// threadOnlyCommandNotice is the usage reply for a command that only means
// something inside a conversation's own thread. Reached from a general
// surface, where typing one is an obvious mistake rather than a typo of a
// pipeline name, so the answer is usage, not "unknown pipeline".
func threadOnlyCommandNotice(command string) (channelscontract.Message, bool) {
	switch command {
	case CloseCommand:
		// There is no conversation on a general surface to end.
		return channelscontract.Warn("⚠️ `/close` ends a conversation — send it inside that " +
			"conversation's own thread. Nothing was closed."), true
	case ExitCommand:
		// Likewise no runtime to release.
		return channelscontract.Warn("⚠️ `/exit` releases a conversation's runtime — send it " +
			"inside that conversation's own thread. Nothing was released."), true
	}
	return channelscontract.Message{}, false
}

// taskPrompt asks for the task of a bare `/<pipeline>` command.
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
func taskPrompt(pipeline, messageID string) channelscontract.Message {
	ask := channelscontract.Warn(fmt.Sprintf("💬 Reply with the task for `/%s`.", pipeline))
	ask.ExpectsReply = true
	ask.InReplyTo = messageID
	return ask
}

// CreateTaskConversation starts a task conversation originating on a channel,
// bound to the origin claimant's channel set — a Pipeline's whole
// `channelRefs`, or (design D-D) just the addressing channel for a
// Coordinator. The origin also snapshots its tooling bindings onto the
// conversation — capabilities come from the wiring that originated it, never
// from the profile. capability is the origin's ALREADY RESOLVED capability
// (see capspec.ResolveCapability), ignored when origin is nil.
//
// reader is the opaque per-channel key of whoever typed the addressing
// command, mirrored onto OriginReader exactly as the bare chat lane's does
// (internal/httpapi/signals.go) — empty when the adapter named none.
func (r *Router) CreateTaskConversation(ctx context.Context, ch *agentopsv1alpha1.Channel, task, sender, reader string, //nolint:revive // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	origin claimants.Claimant, capability agentopsv1alpha1.AgentCapabilitySpec) (*state.ConversationRecord, error) {
	profile := capability.ProfileName()
	title := taskTitle(task, profile)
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
	first := state.InputItem{
		ID: newInputID(), Type: state.InputTask,
		Payload: task, ReceivedAt: time.Now(),
		// A command is typed on a surface, so its origin is that CHANNEL —
		// which is the one destination it is not delivered to, and the
		// sender is who it is attributed to everywhere else.
		Origin: &state.InputOrigin{
			Kind: state.OriginChannel, Name: ch.Name, Sender: sender,
		},
	}
	conv := &state.ConversationRecord{
		ChannelRefs: r.boundChannels(origin, ch),
		ProfileRef:  profile,
		Title:       title,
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
		var snapErr error
		if nodeKind, snapErr = r.snapshotClaimant(ctx, conv, origin, capability); snapErr != nil {
			return conv, snapErr
		}
	}
	if _, err := namewords.AllocateName(ctx, r.Conversations, "task", namewords.Words(nameWords), conv); err != nil {
		return conv, err
	}
	// The first input is queued once the conversation exists: the queue is keyed
	// by the name AllocateName just settled.
	if err := r.Inputs.Submit(ctx, conv.Name, first.ID, first, nil); err != nil {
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
		InputID: first.ID, Detail: title,
	})
	return conv, nil
}

// taskTitle is an addressed command's conversation title.
//
// NOT cut to Telegram's own topic-name shape — see `memberTitle`'s own
// comment: Telegram enforces its own 128-character topic-name cap at the
// adapter, and a manager-side cut of THAT shape here was one transport's
// limit imposed on every channel and the console's own views.
//
// Still bounded, by agentopsv1alpha1.MaxConversationTitle — a different
// bound for a different reason: an addressed command's task is typed by
// a person and stored verbatim into an etcd-permanent field otherwise.
func taskTitle(task, profile string) string {
	words := strings.Join(strings.Fields(task), " ")
	if profile != "" {
		return agentopsv1alpha1.BoundConversationTitle(titlePrefixProfile + profile + ": " + words)
	}
	return agentopsv1alpha1.BoundConversationTitle(titlePrefixTask + words)
}

// snapshotClaimant writes the claimant's resolved wiring onto a new
// conversation and returns the activity node kind the claimant is drawn as.
func (r *Router) snapshotClaimant(ctx context.Context, conv *state.ConversationRecord, origin claimants.Claimant,
	capability agentopsv1alpha1.AgentCapabilitySpec) (string, error) {
	nodeKind := activity.NodePipeline
	conv.Toolsets = capspec.ToolsetBindingOf(capability.Toolsets)
	conv.MCPConfigs = capspec.ToolingBindingOf(capability.MCPConfigs)
	// Same helper the signal lane calls, over the same claimant's already
	// resolved capability. An addressed command grants its wiring, and the
	// execution identity and the storage are part of that wiring, not half
	// of it.
	snap, err := r.Peers.Snapshot(ctx, origin.GetName(), capability)
	if err != nil {
		return "", fmt.Errorf("snapshot the execution wiring of %s: %w", origin.GetName(), err)
	}
	conv.RuntimeRef = snap.RuntimeRef
	conv.ServiceAccountName = snap.ServiceAccountName
	conv.ContextClaimName = snap.ContextClaim
	conv.WorkspaceClaimName = snap.WorkspaceClaim
	// Repositories, agentFile and workingDir are resolved and snapshotted
	// here too (multi-repo-workspace design D2) — an addressed command
	// grants its wiring in full, and the workspace layout is part of that
	// wiring exactly as the claims above it are.
	repos := capspec.ResolveRepositories(ctx, r.Reader, r.Namespaces.Control, capability)
	conv.Repositories = capspec.RepositoriesOf(repos.Repositories)
	conv.AgentFile = capspec.AgentFileOf(repos.AgentFile)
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
	if origin.ClaimantKind() == claimants.ClaimantCoordinator {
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
	return nodeKind, nil
}
