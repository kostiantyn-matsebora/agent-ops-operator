// Package send is the conversations module's use case for a person typing into
// the console: start a conversation from the console's one signal source, or
// reply into one it holds a thread on. Both go out as ordinary chat signals
// through the console's SIGNAL identity; nothing is posted through the channel
// side, so an op the console rendered can never come back as input.
package send

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	signal "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// Cluster is the read of the cached objects.
type Cluster interface {
	Get(kind, name string) *kernel.Object
}

// Channels is the read of the console channel.
type Channels interface {
	Primary() string
}

// Readers keys a reader.
type Readers interface {
	ReaderKey(identity string) string
}

// Transcripts holds the local bubble a reply leaves.
type Transcripts interface {
	AppendLocal(id, thread, sender, text string) contract.Message
}

// MarkRead advances the sender's own watermark after a reply.
type MarkRead interface {
	MarkRead(ctx context.Context, actor string, marks []contract.ReadMark) ([]contract.ReadOutcome, error)
}

// Handler starts and replies.
type Handler struct {
	cluster     Cluster
	channels    Channels
	readers     Readers
	transcripts Transcripts
	submitter   signal.Submitter
	reads       MarkRead
	read        func(obj *kernel.Object, reader string) string
}

// Deps are what New composes the handler over. ReadTime reads the watermark a
// conversation's own state reports for a reader.
type Deps struct {
	Cluster     Cluster
	Channels    Channels
	Readers     Readers
	Transcripts Transcripts
	Submitter   signal.Submitter
	Reads       MarkRead
	ReadTime    func(obj *kernel.Object, reader string) string
}

// New builds the handler.
func New(d Deps) *Handler {
	return &Handler{
		cluster: d.Cluster, channels: d.Channels, readers: d.Readers, transcripts: d.Transcripts,
		submitter: d.Submitter, reads: d.Reads, read: d.ReadTime,
	}
}

// StartRequest is a start. It names a SOURCE, never a pipeline: who answers is
// DECLARED by the Pipeline that claimed that source, which is the origination
// invariant's actual point.
type StartRequest struct {
	Source string
	Task   string
	// Identity is who the request is attributed to.
	Identity string
}

// Start opens a conversation from the console's signal source. Nothing is
// remembered here: the message this starts comes BACK as an ordinary delivery
// carrying its own sender, and a reload reads it from the conversation's record.
func (h *Handler) Start(ctx context.Context, in StartRequest) (contract.Started, *contract.Refusal) {
	if strings.TrimSpace(in.Task) == "" {
		return contract.Started{}, invalid("task is required")
	}
	if !h.submitter.Available() {
		return contract.Started{}, &contract.Refusal{
			Kind: contract.RefusedConflict, Message: "this console holds no signal identity, so it cannot start conversations",
			Detail: map[string]string{"fix": "declare a SignalAdapter with servedBy pointing at this ChannelAdapter, plus a SignalSource"},
		}
	}
	source := in.Source
	if source == "" {
		source = h.submitter.Source()
	}
	// One console holds ONE signal identity, so it can originate from one
	// source. Naming another is refused rather than silently redirected.
	if source != h.submitter.Source() {
		return contract.Started{}, invalid("this console originates only from source " + h.submitter.Source())
	}
	// Refuse BEFORE posting when nothing claims the source, so the operator gets
	// the Wired=False reason rather than a signal that vanishes.
	if src := h.cluster.Get(kernel.KindSignalSources, source); src != nil {
		if c := src.Condition("Wired"); c != nil && c.Status != "True" {
			return contract.Started{}, &contract.Refusal{
				Kind: contract.RefusedConflict, Message: "this console's signal source is not claimed by any Ready Pipeline, so nothing would answer",
				Detail: map[string]string{"reason": c.Reason, "message": c.Message, "fix": "add " + source + " to a Ready Pipeline's signalSourceRefs"},
			}
		}
	}
	res, err := h.submitter.Start(ctx, signal.StartRequest{
		Channel: h.channels.Primary(), Sender: in.Identity, Reader: h.readers.ReaderKey(in.Identity), Task: in.Task,
	})
	if err != nil {
		log.Printf("origination failed: %s", sanitize(err))
		return contract.Started{}, &contract.Refusal{Kind: contract.RefusedUpstream, Message: err.Error()}
	}
	if res.DropReason != "" {
		// The manager dropped it and said why. That reason is the answer, not an
		// error to translate.
		return contract.Started{}, &contract.Refusal{Kind: contract.RefusedConflict, Message: res.DropReason}
	}
	log.Printf("console write: action=start-conversation identity=%q source=%q", in.Identity, source)
	return contract.Started{Source: source, Note: "the claiming Pipeline answers; the conversation appears in the list once created"}, nil
}

// ReplyRequest is a typed message into one conversation.
type ReplyRequest struct {
	Name     string
	Text     string
	Identity string
}

const notJoined = "this conversation has no console thread — add the console channel to its pipeline's channels[] to join it"

// Reply posts a person's typed message as a REPLY chat signal. The conversation
// must already be joined and carry a correlation id; joined is checked FIRST, so
// an observed conversation's refusal says how to join it rather than reporting a
// correlation gap that is beside the point.
func (h *Handler) Reply(ctx context.Context, in ReplyRequest) (contract.Message, *contract.Refusal) {
	if strings.TrimSpace(in.Text) == "" {
		return contract.Message{}, invalid("text is required")
	}
	obj := h.cluster.Get(kernel.KindConversations, in.Name)
	if obj == nil {
		return contract.Message{}, &contract.Refusal{Kind: contract.RefusedNotFound, Message: domain.NoSuchConversation}
	}
	thread, ok := domain.ThreadFor(obj, h.channels.Primary())
	if !ok {
		return contract.Message{}, &contract.Refusal{Kind: contract.RefusedConflict, Message: notJoined}
	}
	correlationID := kernel.ConversationView(obj).Spec.CorrelationID
	if correlationID == "" {
		return contract.Message{}, &contract.Refusal{
			Kind: contract.RefusedConflict, Message: "this conversation predates correlation ids, so a reply cannot be routed to it",
		}
	}
	reader := h.readers.ReaderKey(in.Identity)
	err := h.submitter.Reply(ctx, signal.ReplyRequest{
		Channel: h.channels.Primary(), CorrelationID: correlationID, ConversationID: obj.Metadata.UID,
		Sender: in.Identity, Reader: reader, Text: in.Text,
	})
	if err != nil {
		log.Printf("reply signal: %s", sanitize(err))
		// A held-back reply (COMPAT-7) and a missing signal identity are the
		// console's own refusals, not an upstream failure: name them so the
		// person learns why, rather than a generic "sending failed".
		if errors.Is(err, signal.ErrManagerTooOld) || errors.Is(err, signal.ErrNoIdentity) {
			return contract.Message{}, &contract.Refusal{Kind: contract.RefusedConflict, Message: err.Error()}
		}
		return contract.Message{}, &contract.Refusal{Kind: contract.RefusedUpstream, Message: "sending failed"}
	}
	msg := h.transcripts.AppendLocal("local:"+domain.NowRFC3339(), thread, in.Identity, strings.TrimSpace(in.Text))
	log.Printf("console write: action=send-message identity=%q conversation=%q", in.Identity, in.Name)
	h.stampRead(ctx, obj, in.Identity, reader)
	return msg, nil
}

// stampRead advances the replying person's OWN watermark and nobody else's:
// without it the conversation just replied to comes back unread to them the
// moment the manager stamps lastActivity. Best-effort, since it is bookkeeping
// about what that person has already seen, and silent when no reader resolves:
// advancing the channel-wide mark would clear the badge for everybody.
func (h *Handler) stampRead(ctx context.Context, obj *kernel.Object, identity, reader string) {
	if reader == "" || h.reads == nil || h.read == nil {
		return
	}
	at := h.read(obj, reader)
	if at == "" {
		return
	}
	mark := contract.ReadMark{Conversation: obj.Metadata.Name, Channel: h.channels.Primary(), ReadAt: at, Reader: reader}
	if _, err := h.reads.MarkRead(ctx, identity, []contract.ReadMark{mark}); err != nil && !errors.Is(err, contract.ErrNoCommandCredential) {
		log.Printf("stamp read %s: %v", obj.Metadata.Name, err)
	}
}

func invalid(msg string) *contract.Refusal {
	return &contract.Refusal{Kind: contract.RefusedInvalid, Message: msg}
}

// sanitize strips CR/LF from an error's text before it reaches a log line: an
// error here can carry user-controlled content (a task's text, a manager-relayed
// reason) that could otherwise forge a second log line.
func sanitize(err error) string {
	return strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\n", "_"), "\r", "_")
}
