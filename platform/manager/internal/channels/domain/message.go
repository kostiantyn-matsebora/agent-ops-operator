package domain

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

// THE MANAGER COMPOSES MEANING; ADAPTERS COMPOSE PRESENTATION.
//
// An outbound op carries a TYPED message, never a rendered string. The manager
// decides WHAT is being said — this is an event, this is the agent's answer,
// this is somebody else's message mirrored here — and the adapter serving the
// surface decides how it looks: which markup, how long a message may be, what
// to do when it is longer, whether labels become a table or a line of k=v.
//
// The rule this replaces was a leak wearing a neutral name. `router.go` used to
// open with "transport-neutral" and then emit `<b>Agents</b>` and `&lt;` —
// Telegram's dialect, composed centrally by the component that knows the least
// about where the message is going, which every other surface then had to
// un-parse.
//
// Two consequences worth stating, because both were bugs before:
//   - Length and escaping belong to the adapter. Telegram caps messages at 4096
//     and breaks on an unescaped `<`; nothing else does. A manager-side fix
//     would be one transport's limits imposed on all of them.
//   - The same semantic message may look different on two surfaces. That is the
//     point of fan-out carrying meaning rather than markup.

// ContractVersion is the outbound message contract adapters must declare on
// GET /channel/ops. Version 1 was the string-valued op (`text`, `title`); an
// adapter still speaking it would receive messages with no `text` field and
// post empty strings, so the endpoint refuses it rather than serving nothing.
// Same posture as the retired `?type=` parameter: fail loudly, name the
// replacement.
//
// IT DID NOT MOVE FOR THE BLOCK GRAMMAR. A body that was markdown is now
// markdown PLUS a block grammar, and both are read by the ADAPTER — the same
// component that already read the markdown. Nothing was added to the wire.
//
// The manager does not parse either one. Carrying a parsed representation beside
// the body would be a second copy of text the message already has, and one the
// manager cannot keep in step with a body it does not read.
//
// Version 3 (conversation-identity): `conversationId` changes meaning from
// the correlation key to the conversation's system identity, and the
// correlation key moves to a new `correlationId` field. An adapter still
// declaring 2 would be handed a `conversationId` that quietly means
// something else, so it is refused rather than served.
//
// Version 4 (channel-output-only design D-f): the obligations changed, not
// the ops shape — a channel is output-only now, so the five retired routes
// answer 410 instead of doing anything. PreviousContractVersion ("3") is
// still served for one manager release (httpapi.Server.contractOK), the
// grace design D-f asks for, so an adapter that has not yet moved keeps
// working until it is refused with the existing 400.
const ContractVersion = "4"

// PreviousContractVersion is the one wire value contractOK still accepts
// beside ContractVersion, for exactly one manager release (design D-f).
// Refused with the existing 400 once Server.RetiredRoutesGraceOver is set.
const PreviousContractVersion = "3"

// The message vocabulary is the channels contract's plain data; domain keeps
// the names the channels module's own code reads it by.
type (
	MessageKind     = contract.MessageKind
	NoticeLevel     = contract.NoticeLevel
	Choice          = contract.Choice
	Message         = contract.Message
	TopicDescriptor = contract.TopicDescriptor
)

const (
	MsgSignal       = contract.MsgSignal
	MsgAnswer       = contract.MsgAnswer
	MsgRelay        = contract.MsgRelay
	MsgNotice       = contract.MsgNotice
	NoticeInfo      = contract.NoticeInfo
	NoticeWarn      = contract.NoticeWarn
	StatusSucceeded = contract.StatusSucceeded
	StatusFailed    = contract.StatusFailed
)

// SignalMessage builds the card for an input that reached the manager as a
// signal (contract.SignalMessage).
func SignalMessage(c SignalCard) Message { return contract.SignalMessage(c) }

// SignalCard is what a signal card is built from.
type SignalCard = contract.SignalCard

// AnswerMessage builds agent output with its run outcome.
func AnswerMessage(body, status string) Message { return contract.AnswerMessage(body, status) }

// RelayMessage builds a user message mirrored onto a sibling channel.
func RelayMessage(origin, sender, body string) Message {
	return contract.RelayMessage(origin, sender, body)
}

// Notice builds an informational message from the manager.
func Notice(body string) Message { return contract.Notice(body) }

// Warn builds a warning from the manager.
func Warn(body string) Message { return contract.Warn(body) }
