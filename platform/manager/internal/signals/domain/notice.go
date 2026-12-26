package domain

import (
	"fmt"
	"strings"
)

// Notice is the plain content of a message owed to the surface a chat signal
// came from. The channels side renders it; the words are the signals module's.
type Notice struct {
	// Text is the prose, in the markdown subset the channels contract names.
	Text string
	// Choices offer each server as a pick, for a surface with controls.
	Choices []Choice
}

// Choice is one pick a notice offers: its label, and the addressed text it
// stands for, so a transport with no controls can print something the reader
// can type.
type Choice struct {
	Label   string
	Command string
}

// The notices a chat signal dropped before fan-out is owed. A person who just
// typed into a chat is waiting; an alert dropping silently is a condition for
// the operator to find, but a question is not. They are fire-and-forget by
// design: a lost notice loses no fact, because the Signal records the Dropped
// reason.

// UnwiredNotice is the refusal for a chat source nothing serves.
func UnwiredNotice(source string) Notice {
	return Notice{Text: fmt.Sprintf(
		"⚠️ Nothing here is wired to answer. No Ready Pipeline or Coordinator serves the chat source **%s**, "+
			"so this message was dropped. Add it to one's sources to give it one.", source)}
}

// UnknownTargetNotice is the refusal for an addressed name nothing carries.
func UnknownTargetNotice(name string) Notice {
	return Notice{Text: fmt.Sprintf(
		"⚠️ Unknown pipeline or coordinator **%s** — see `/%s`.", name, ListCommand)}
}

// CapacityNotice is the refusal when the pending backlog is full.
func CapacityNotice() Notice {
	return Notice{Text: "⚠️ At capacity — too many conversations are already " +
		"waiting for a runtime slot, so this message was dropped. Try again once the backlog clears."}
}

// Server is a claimant as the ambiguity notice names it: its name and the
// profile answering for it.
type Server struct {
	Name    string
	Profile string
}

// AmbiguousNotice renders the refusal a bare message gets on a surface several
// pipelines serve.
//
// It is the TEACHING MOMENT, not an error string: somebody who has never heard
// of the listing command finds out the addressed form exists at the one moment
// they need it, so it names every server with the profile answering for it and
// shows the form ready to copy. It also OFFERS each Pipeline as a choice: the
// person has already typed their task, so a surface with controls can send THAT
// text to the Pipeline they pick rather than making them type it again.
func AmbiguousNotice(servers []Server) Notice {
	var b strings.Builder
	fmt.Fprintf(&b, "🤔 **%d pipelines/coordinators serve this chat, so I don't know who you meant.**\n\n", len(servers))
	b.WriteString("Address one of them:\n")
	choices := make([]Choice, 0, len(servers))
	for i := range servers {
		fmt.Fprintf(&b, "• `/%s <task>` — %s\n", servers[i].Name, servers[i].Profile)
		choices = append(choices, Choice{Label: servers[i].Name, Command: "/" + servers[i].Name})
	}
	fmt.Fprintf(&b, "\nYour message was not sent to anyone. `/%s` shows this list any time.", ListCommand)
	return Notice{Text: b.String(), Choices: choices}
}
