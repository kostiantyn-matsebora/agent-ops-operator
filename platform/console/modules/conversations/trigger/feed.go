package trigger

import (
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Stream events the module emits.
const (
	// ConversationEvent is one Conversation change, projected for the connection.
	ConversationEvent = "conversation"
	// MessageEvent is one transcript append, whole.
	MessageEvent = "message"
	// VocabularyEvent says only that the manager's vocabulary moved: SNAPSHOTS ARE
	// AUTHORITATIVE, so the browser re-fetches it rather than this connection
	// carrying a second copy of the listing.
	VocabularyEvent = "vocabulary"
)

// Projector projects a changed Conversation for one reader.
type Projector interface {
	Row(obj *kernel.Object, reader string) contract.Summary
	View(obj *kernel.Object, reader string) contract.View
}

// Conversations is the `conversation` feed. The reader is per CONNECTION,
// because unreadness is answered for whoever is asking. A delete carries its
// identity and type ALONE (there is no object left to project), and so does a
// resync, whose whole meaning is "stop trusting what you hold and read the
// snapshot".
func Conversations(p Projector, readers Readers, deltas func() (<-chan core.Delta, func())) core.Feed {
	return core.SubscribedFeed(ConversationEvent, deltas, func(r *http.Request, d core.Delta) any {
		if d.Kind != kernel.KindConversations {
			return nil
		}
		ev := contract.ConversationEvent{Type: d.Type, Name: d.Name}
		if d.Object == nil || d.Type == "DELETED" || d.Type == core.DeltaResync {
			return ev
		}
		reader := readers.ReaderKey(core.Identity(r))
		row := p.Row(d.Object, reader)
		view := p.View(d.Object, reader)
		ev.Row, ev.View = &row, &view
		return ev
	})
}

// Messages is the `message` feed.
func Messages(subscribe func() (<-chan contract.Message, func())) core.Feed {
	return core.SubscribedFeed(MessageEvent, subscribe, nil)
}

// Vocabulary is the `vocabulary` feed.
func Vocabulary(subscribe func() (<-chan struct{}, func())) core.Feed {
	return core.SubscribedFeed(VocabularyEvent, subscribe, func(*http.Request, struct{}) any {
		return map[string]string{"reason": "revision changed"}
	})
}
