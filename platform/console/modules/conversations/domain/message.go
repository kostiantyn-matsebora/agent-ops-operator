package domain

import (
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Render composes the plain-text form of a message for a transcript entry.
// Markdown passes through untouched — the SPA renders it — but the structured
// fields are laid out here, because the console is the surface that can show
// them most fully.
func Render(m *contract.OpMessage) string {
	if m == nil {
		return ""
	}
	switch m.Kind {
	case "relay":
		who := m.Origin
		if m.Sender != "" {
			who = m.Origin + "/" + m.Sender
		}
		return "💬 **" + who + "**: " + m.Body
	case "signal":
		return signalCard(m)
	default:
		return m.Body
	}
}

// signalCard is A CARD, NOT A SENTENCE. Every part is its own block, and the two
// questions a reader has first, what fired and where it came from, are answered
// before anything else. It once ran title, attribution, labels and the payload
// together with single newlines and no fence; markdown reflows that into ONE
// line, so the source was buried mid-sentence among a dozen chips and the raw
// JSON trailed off the end of it.
func signalCard(m *contract.OpMessage) string {
	var parts []string
	shown := map[string]bool{}
	if m.Title != "" {
		parts = append(parts, "**"+m.Title+"**")
		for _, w := range strings.Fields(strings.ReplaceAll(m.Title, ":", " ")) {
			shown[w] = true
		}
	}
	if from := signalOrigin(m, shown); len(from) > 0 {
		parts = append(parts, strings.Join(from, " · "))
	}
	// LABELS AS A TABLE. A row per label is scannable: a reader looks down one
	// column for the key they want. Joined into a line they are a run of `k=v`
	// nobody reads, which is what shipped.
	if rows := labelRows(m, shown); len(rows) > 0 {
		parts = append(parts, "| label | value |\n|---|---|\n"+strings.Join(rows, "\n"))
	}
	// The payload is NOT here: it travels separately so the browser can collapse
	// it (SignalPayload), except the manager's own text, which is prose and reads
	// inline.
	if m.OriginKind == kernel.OriginManager && m.Body != "" {
		parts = append(parts, m.Body)
	}
	if m.InputRef != "" {
		parts = append(parts, "_full event: `conversationinput/"+m.InputRef+"`_")
	}
	return strings.Join(parts, "\n\n")
}

// signalOrigin is WHERE IT CAME FROM, on its own line and labelled: the first
// thing asked of any alert. It records what it states in shown. The pipeline is
// omitted when blank rather than filled in, since it is inferred and an empty
// value means "not determinable", not "none".
func signalOrigin(m *contract.OpMessage, shown map[string]bool) []string {
	var from []string
	switch {
	case m.OriginKind == kernel.OriginManager:
		// THE MANAGER'S OWN HAND. Source carries the rule that produced the input,
		// so printing it under "Source" would name a SignalSource nobody declared.
		from = append(from, "**From** `"+kernel.OriginManager+"`")
		if m.Source != "" {
			from = append(from, "**Rule** `"+m.Source+"`")
			shown[m.Source] = true
		}
	case m.Source != "":
		from = append(from, "**Source** `"+m.Source+"`")
		shown[m.Source] = true
	}
	if m.Pipeline != "" {
		from = append(from, "**Pipeline** `"+m.Pipeline+"`")
		shown[m.Pipeline] = true
	}
	return from
}

// labelRows renders a signal's labels as table rows, omitting any whose VALUE
// the card has already stated.
//
// Suppressed by VALUE, not by key name: a label is redundant only when what it
// says is already on the card, which is a fact about this message rather than
// about the k8s-events vocabulary. An adapter naming its labels differently
// gets the same treatment for free.
//
// Sorted, so a re-derived card does not reshuffle and read as a new one.
func labelRows(m *contract.OpMessage, shown map[string]bool) []string {
	keys := make([]string, 0, len(m.Labels))
	for k := range m.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]string, 0, len(keys))
	for _, k := range keys {
		v := m.Labels[k]
		if v == "" || shown[v] {
			continue
		}
		rows = append(rows, "| `"+k+"` | "+v+" |")
	}
	return rows
}

// SignalPayload is the raw event document of a `signal`, for a surface that can
// put it behind a control. Empty for every other kind — an answer, a relay and
// a notice are prose to be read, not documents to be opened.
//
// Empty too for a manager-origin signal: its body is the manager's own task
// text, a few sentences a person watching the thread is MEANT to read
// (conversation-provenance: "a person watching sees the hand-back"), not an
// event document to fold away. Render puts it inline instead.
func SignalPayload(m *contract.OpMessage) string {
	if m == nil || m.Kind != "signal" || m.OriginKind == kernel.OriginManager {
		return ""
	}
	return strings.TrimSpace(m.Body)
}

// SignalSeverity is the raw severity rating of a `signal`, for a surface
// that can tint it. Empty for every other kind, mirroring SignalPayload —
// and empty whenever the originating signal carried none, matching the
// wire's own `omitempty`.
func SignalSeverity(m *contract.OpMessage) string {
	if m == nil || m.Kind != "signal" {
		return ""
	}
	return m.Severity
}
