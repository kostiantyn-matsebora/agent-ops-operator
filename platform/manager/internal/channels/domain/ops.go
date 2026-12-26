package domain

import (
	"strconv"
	"strings"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// OpKind is an outbound channel operation kind.
type OpKind string

const (
	// OpEnsureTopic asks the channel implementation to create a thread for a
	// conversation; completed with the thread id.
	OpEnsureTopic OpKind = "ensure-topic"
	// OpSend asks the channel implementation to post a message.
	OpSend OpKind = "send"
	// OpCloseTopic asks the channel implementation to archive/close a
	// conversation's thread; completed with an empty body.
	//
	// Enqueued when a conversation reaches phase Closed, and recorded in
	// status.threadsArchived[] — which is what makes it re-derivable, since the
	// object survives its close. An adapter that ignores the kind leaves an
	// open topic behind, which a person can close by hand.
	OpCloseTopic OpKind = "close-topic"
	// OpDeleteConversation reports that a Conversation is gone for good;
	// completed with an empty body. Carries the thread id and a notice.
	//
	// It REPORTS A FACT rather than instructing an adapter about a thread,
	// which is why it is named for the conversation: what ending means for a
	// thread is the adapter's decision — post a tombstone, archive, rename,
	// delete. Telegram cannot even post into an archived topic without
	// un-archiving first, and that is precisely the knowledge the manager does
	// not have.
	//
	// It REPLACES close-topic on the deletion path. A conversation being
	// deleted gets one or the other, never both, so no adapter has to work out
	// whether a pair means one ending or two.
	//
	// Unlike close-topic this is NOT derivable: the CR it belongs to is
	// disappearing, so there is nowhere to record what is owed. The deleting
	// Conversation holds a finalizer while it is outstanding, and failure is
	// retried by the bus (the "out.<channel> delete-conversation" row: 3
	// attempts, never parked) — the finalizer's own grace period, not this op's
	// dedup state, is what eventually gives up.
	OpDeleteConversation OpKind = "delete-conversation"
)

// OpResult completes an operation.
type OpResult struct {
	ThreadID string `json:"threadId,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Op ids are a prefix naming the op's shape, then ":"-separated segments. The
// prefixes are the only place those shapes are named; joinOpID and splitOpID
// are the only place the separator is.
const (
	opIDSeparator   = ":"
	opPrefixTopic   = "topic"
	opPrefixClose   = "close"
	opPrefixGone    = "gone"
	opPrefixInput   = "input"
	opPrefixSend    = "send"
	runReplyMinSegs = 3 // conversation, channel, run id
)

// joinOpID builds an op id: the shape prefix, then its segments.
func joinOpID(prefix string, segments ...string) string {
	return prefix + opIDSeparator + strings.Join(segments, opIDSeparator)
}

// splitOpID is joinOpID's inverse: the segments after prefix, or false when id
// is of another shape or has none. Every Parse*OpID goes through it.
func splitOpID(id, prefix string) ([]string, bool) {
	rest, ok := strings.CutPrefix(id, prefix+opIDSeparator)
	if !ok {
		return nil, false
	}
	return strings.Split(rest, opIDSeparator), true
}

// EnsureTopicOpID is the stable id of a conversation's ensure-topic op on one
// channel. ':' keeps the id a single URL path segment for
// /channel/ops/{id}/done. The reopen counter keeps the id STABLE (so
// reconciliation re-derives it) while making each reopen's request distinct —
// without it a reopen's ensure-topic dedups against the original topic
// creation and never reaches the adapter.
//
// UID, not just name: AllocateName reuses a name once its holder is deleted,
// and the bus's own dedup window outlives any one Conversation. A freshly
// created object sharing a deleted one's exact name would otherwise derive the
// SAME id as that deleted conversation's already-completed ensure-topic,
// silently dropping the new one's own enqueue.
func EnsureTopicOpID(conversation, id, channel string, reopens int) string {
	op := joinOpID(opPrefixTopic, conversation, id, channel)
	if reopens > 0 {
		op += ":r" + strconv.Itoa(reopens)
	}
	return op
}

// SendOpID is the id of a fire-and-forget send: fresh each time, so a send is
// never suppressed by dedup.
func SendOpID(epoch, seq string) string { return joinOpID(opPrefixSend, epoch, seq) }

// CloseTopicOpID is the stable id of a conversation's close-topic op on one
// channel. Exported because the finalizer asks whether it is still outstanding.
//
// UNPUBLISHED SHAPE — unlike RunReplyOpID/InputOpID (ADA-15, MGR-6.2), this id
// names no contract an adapter may parse, so it carries conv.ID for the same
// reason EnsureTopic's does: a name AllocateName reuses once its holder is
// deleted must not derive the same id as a PRIOR life's already-settled
// close, or a recreated conversation's own close-topic silently dedups away.
func CloseTopicOpID(conversation, id, channel string) string {
	return joinOpID(opPrefixClose, conversation, id, channel)
}

// DeleteConversationOpID is the stable id of a conversation's
// delete-conversation op on one channel. The finalizer asks whether it is still
// outstanding.
//
// UNPUBLISHED SHAPE, same note as CloseTopicOpID: carries conv.ID so a
// recreated conversation sharing a deleted one's name is never told "gone"
// via an id the dedup window already settled for the conversation it replaced.
func DeleteConversationOpID(conversation, id, channel string) string {
	return joinOpID(opPrefixGone, conversation, id, channel)
}

// ParseCloseTopicOpID splits a close-topic op id back into its parts. Channel
// names cannot contain ":" (they are Kubernetes object names), so the split is
// unambiguous. The conversation's ID occupies the third segment but is of no
// use to a caller that already has op.Conversation in hand, so it is not
// returned.
func ParseCloseTopicOpID(id string) (conversation, channel string, ok bool) {
	parts, ok := splitOpID(id, opPrefixClose)
	if !ok || len(parts) != 3 {
		return "", "", false
	}
	return parts[0], parts[2], true
}

// InputOpID is the stable id of one input's delivery on one channel.
func InputOpID(conversation, inputID, channel string) string {
	return joinOpID(opPrefixInput, conversation, inputID, channel)
}

// RunReplyOpID is the stable id of one run's reply on one channel. Exported
// because completion has to map the op back to the run it delivers.
func RunReplyOpID(conversation, channel, runID string) string {
	return joinOpID(opPrefixSend, conversation, channel, runID)
}

// RunReply names the parts of a run-reply op id.
type RunReply struct {
	Conversation, Channel, RunID string
}

// ParseRunReplyOpID splits a reply op id back into its parts, reporting false
// for any other id. Completion uses it to mark the run/channel pair delivered
// without the op having to carry redundant fields.
func ParseRunReplyOpID(id string) (RunReply, bool) {
	// Conversation and channel are Kubernetes object names, so they cannot
	// contain ':'; a run id could in principle, so the REMAINDER is the run.
	parts, ok := splitOpID(id, opPrefixSend)
	if !ok || len(parts) < runReplyMinSegs {
		return RunReply{}, false
	}
	return RunReply{Conversation: parts[0], Channel: parts[1], RunID: strings.Join(parts[2:], opIDSeparator)}, true
}

// IsRunReply reports whether an op id has the run-reply shape.
func IsRunReply(id string) bool {
	_, ok := ParseRunReplyOpID(id)
	return ok
}

// OutKind resolves which of the "out" family's command kinds an op's queue
// declaration lives under: a conversation disappearing for good is always
// KindOutDeleteConversation regardless of stability; topic ops are
// KindOutTopic; every other stable op (run reply, input card, and the
// farewell/reopen/escalation notices, which the reconciler re-derives on every
// pass) is KindOutStable; a fresh-id-every-call op is KindOutEphemeral.
func OutKind(kind OpKind, stable bool) command.Kind {
	switch {
	case kind == OpDeleteConversation:
		return command.KindOutDeleteConversation
	case kind == OpEnsureTopic || kind == OpCloseTopic:
		return command.KindOutTopic
	case stable:
		return command.KindOutStable
	default:
		return command.KindOutEphemeral
	}
}

// GeneralKey is the ordering key of an op bound to no conversation (a
// general-surface notice). Transport keys must be non-empty, and a Kubernetes
// object name cannot start with an underscore, so it never collides with a
// conversation.
const GeneralKey = "_general"

// OutKey derives the ordering key every "out.<channel>" queue declares: the
// conversation. The channel is the queue itself, so a key names only what is
// left to order within it.
func OutKey(conversation string) command.Key {
	if conversation == "" {
		return GeneralKey
	}
	return command.Key(conversation)
}

// ConversationFromKey recovers OutKey's conversation — the bus treats Key as
// opaque, but this package minted it, so only this package may read it back.
func ConversationFromKey(key command.Key) string {
	if key == GeneralKey {
		return ""
	}
	return string(key)
}

// StateAfterFail infers a task's state immediately after a Fail call from
// information already in hand: exhausting the queue's declared attempts, or a
// non-retryable code on any attempt, moves the task to Dead instead of back to
// Retrying. A round trip to learn this is exactly the server read the local
// pending/settled mirror exists to avoid.
func StateAfterFail(code command.ErrorCode, attempt, maxAttempts int) command.TaskState {
	if code.Retryable() && attempt < maxAttempts {
		return command.StateRetrying
	}
	return command.StateDead
}
