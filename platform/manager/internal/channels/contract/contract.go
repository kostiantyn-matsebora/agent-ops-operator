// Package contract is what the channels module accepts and answers to the
// modules around it: the questions a signal asks about a chat surface, the
// delivery of a notice on it, and the in-place answer of a chat command. It
// carries plain data — no CRD type, no client (manager-modulith design D4).
// Only the part another module needs is here; the module's own verbs arrive
// with the module (section 7).
package contract

// ChannelQuery asks whether a Channel exists.
type ChannelQuery struct {
	Name string `json:"name"`
}

// ChannelExists answers a ChannelQuery.
type ChannelExists struct {
	Exists bool `json:"exists"`
}

// ChatTextQuery asks how a chat payload reads: as the addressed form
// `/<name> <task>`, and whether it is a command whose whole result is a reply.
type ChatTextQuery struct {
	Text string `json:"text"`
}

// ChatText answers a ChatTextQuery.
type ChatText struct {
	// Addressed is true when the text parsed as `/<name> ...`.
	Addressed bool `json:"addressed"`
	// Target and Task are the name and the rest of an addressed text.
	Target string `json:"target,omitempty"`
	Task   string `json:"task,omitempty"`
	// AnswersInPlace is true for a command that only answers — the listing,
	// /close, /exit, a bare /<name> — and opens and continues nothing.
	AnswersInPlace bool `json:"answersInPlace,omitempty"`
}

// Choice is one pick a notice offers.
type Choice struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}

// Notify posts a warning on the Channel a chat signal came from, linked to the
// message that provoked it. It is fire-and-forget: a lost notice loses no
// fact.
type Notify struct {
	Channel   string   `json:"channel"`
	InReplyTo string   `json:"inReplyTo,omitempty"`
	Text      string   `json:"text"`
	Choices   []Choice `json:"choices,omitempty"`
}

// Notified answers a Notify.
type Notified struct{}

// AnswerCommand answers, in place, a chat command typed on a general surface.
type AnswerCommand struct {
	Channel string `json:"channel"`
	Text    string `json:"text"`
	Sender  string `json:"sender,omitempty"`
	// Message is the transport's own handle for the message that arrived.
	Message string `json:"message,omitempty"`
	Reader  string `json:"reader,omitempty"`
}

// The outcomes of an AnswerCommand.
const (
	// OutcomeAnswered: the command was answered; nothing is left to store.
	OutcomeAnswered = "answered"
	// OutcomeNoChannel: the Channel is unknown — nowhere to answer.
	OutcomeNoChannel = "no-channel"
	// OutcomeNotACommand: the text is not an in-place command.
	OutcomeNotACommand = "not-a-command"
)

// Answered answers an AnswerCommand.
type Answered struct {
	Outcome string `json:"outcome"`
}
