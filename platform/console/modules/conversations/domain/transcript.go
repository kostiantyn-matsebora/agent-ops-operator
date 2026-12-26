package domain

import (
	"sort"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// The transcript a person reads is the LIVE buffer merged with the DURABLE
// record, on every read, the record winning where both hold the same thing.
// The live buffer is in-memory and bounded; the record is status.runs[]. A
// message present in both appears ONCE, matched by the input or run it stands
// for rather than by comparing text. What only the buffer holds (acks and
// notices) is kept, and what a restart emptied is read back from the record.

// TranscriptKind maps a contract message kind onto a transcript bubble, and
// composes the relay attribution the UI shows in place of a kind label.
//
// This replaced a prefix match against "💬 <b>" and a list of emoji markers —
// the console reverse-engineering Telegram HTML the manager had rendered for a
// different surface. A message kind is now stated, so nothing here can be
// wrong about it.
//
// A relay whose ORIGIN is this console's own channel is one of this surface's
// users' messages coming back, so it renders as a local message rather than as
// somebody else's words. The speaker is named for a reader: the sender when one
// is known, and never an internal kind identifier.
func TranscriptKind(m *contract.OpMessage, ownChannel string) (kind, sender string) {
	if m == nil {
		return contract.MsgAgent, ""
	}
	switch m.Kind {
	case "relay":
		if ownChannel != "" && m.Origin == ownChannel {
			return contract.MsgLocal, m.Sender
		}
		who := m.Origin
		if m.Sender != "" {
			who = m.Origin + "/" + m.Sender
		}
		return contract.MsgRelay, who
	case "notice":
		return contract.MsgAck, ""
	case "signal":
		if m.OriginKind == kernel.OriginManager {
			// The manager's own hand (coordinator-move-per-turn): named as the
			// speaker, so the card is not attributed to a SignalSource.
			return contract.MsgSignal, kernel.OriginManager
		}
		return contract.MsgSignal, ""
	default:
		return contract.MsgAgent, ""
	}
}

// countedKinds are the message kinds a person has to read on this console's
// own thread — the signal that opened or advanced the conversation, an agent
// answer, or a relayed message from somebody on another channel. Everything
// else (an ack or notice, a console user's own words, a run event) is
// excluded by its KIND, which `TranscriptKind` already assigns — there is no
// second rule layered on top that re-derives "is this the reader's own
// message" from the sender.
func isCounted(kind string) bool {
	switch kind {
	case contract.MsgSignal, contract.MsgAgent, contract.MsgRelay:
		return true
	}
	return false
}

// CountUnread counts the counted-kind messages after watermark, and reports
// the single most recent counted message regardless of watermark.
//
// That second value is read by TWO callers for two different reasons: the
// row's snippet always wants the thread's latest meaningful moment, and
// opening a conversation (design D-D) reports read up to exactly that time —
// never a locally generated "now" — so both read the same computation rather
// than agreeing on it by convention.
//
// watermark == "" counts everything: a thread never read has no watermark to
// be after, and counting from "the beginning of time" is what "never read"
// means.
func CountUnread(messages []contract.Message, watermark string) (count int, newest contract.Message, hasNewest bool) {
	wm, hasWM := ParseAt(watermark)
	for i := range messages {
		m := &messages[i]
		if !isCounted(m.Kind) || m.InternalRound {
			continue
		}
		at, ok := ParseAt(m.At)
		if !ok {
			continue // an uncounted-kind message with no time is not evidence either way
		}
		if !hasNewest || at.After(mustParseAt(newest.At)) {
			newest = *m
			hasNewest = true
		}
		if !hasWM || at.After(wm) {
			count++
		}
	}
	return count, newest, hasNewest
}

// mustParseAt reads a Message.At that CountUnread already proved parses —
// newest is only ever set from a message that passed ParseAt above.
func mustParseAt(s string) time.Time {
	t, _ := ParseAt(s)
	return t
}

// NowRFC3339 is the stamp a message is created with.
func NowRFC3339() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func OlderThan(ts string, d time.Duration) bool {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return false
	}
	return time.Since(t) > d
}

// InputIDOf reads the input id out of a delivery op id
// ("input:<conversation>:<input>:<channel>"), or "" for any other op.
//
// The correlation between the buffer and the record is an ID, not a string
// comparison — which is the difference between a merge that is right and one
// that is usually right.
//
// NEITHER <conversation> NOR <channel> CAN CONTAIN ':' — both are Kubernetes
// object names — but <input> CAN: a coordination dedup id is itself
// colon-delimited ("member:<conversation>:<runId>",
// "escalate:<conversation>:<nanotime>", internal/chat/coordinate.go). Splitting
// on every ':' and demanding exactly 4 parts silently returned "" for such an
// id, which broke the live/record merge for a member's result delivered to its
// parent: the SAME input rendered once from the live buffer (recordID "") and
// once again from the durable record (item #15 QA, bug 2). Only the FIRST and
// LAST ':' in the remainder after the "input:" prefix are structural, so they
// are what bound the slice — everything between them is the input id,
// whatever it contains.
func InputIDOf(opID string) string {
	const prefix = "input:"
	rest, ok := strings.CutPrefix(opID, prefix)
	if !ok {
		return ""
	}
	first := strings.Index(rest, ":")
	last := strings.LastIndex(rest, ":")
	if first < 0 || last <= first {
		return ""
	}
	return rest[first+1 : last]
}

// RunIDOf reads the run out of a reply op id (`send:<conv>:<channel>:<runId>`),
// which is what lets the merge tell a buffered answer from the durable record
// of the SAME run without comparing a single character of either.
//
// <runId> is the LAST segment and, unlike <input> above, is never known to
// contain ':' today — but the manager's own ParseRunReplyOpID already treats it
// as the REMAINDER after the third ':' rather than assuming a 4-way split, and
// this mirrors that rather than drifting from it.
func RunIDOf(opID string) string {
	parts := strings.SplitN(opID, ":", 4)
	if len(parts) != 4 || parts[0] != "send" {
		return ""
	}
	return parts[3]
}

// MergeTranscript returns the thread as it should be read: the live buffer plus
// every durable message the buffer no longer holds, in time order.
//
// ownChannel is this console's Channel, which is how a recorded message is
// attributed: typed HERE, typed on another surface, or an event no surface
// displayed at all.
func MergeTranscript(thread, ownChannel string, live []contract.Message, runs []kernel.Run, conv contract.Summary) []contract.Message {
	liveRuns, liveInputs := liveIdentities(live)
	out := make([]contract.Message, 0, len(live)+len(runs))
	out = append(out, live...)
	for i := range runs {
		r := &runs[i]
		for _, in := range r.Inputs {
			if in.Text == "" || liveInputs[in.ID] || in.Origin == kernel.OriginMember {
				continue // coordination plumbing — the invoke card already shows it
			}
			out = append(out, recordedMessage(thread, ownChannel, in, conv))
		}
		if r.Result == "" || liveRuns[r.RunID] {
			// A run with no result said nothing, and an empty line would be a lie; one
			// already on screen as a live op must not be doubled.
			continue
		}
		out = append(out, recordedAnswer(thread, r))
	}
	markInternalRounds(out, runs)
	sortByTime(out)
	return out
}

// liveIdentities names what the buffer already shows, by id.
//
// The RUNS: this was a multiset of the answer TEXT, and structured output broke
// it in one release (the manager sends `body` flattened from the blocks it
// parsed, `status.runs[].result` holds the raw text), so every answer rendered
// TWICE. An id also fixes the case the multiset was built for: two runs that
// answered identically are two ids, so neither is collapsed.
//
// The INPUTS: by id, not the text. A bubble typed here, its delivered copy and
// the record entry are ONE message wearing three ids, and text matching is what
// made that guesswork.
func liveIdentities(live []contract.Message) (runs, inputs map[string]bool) {
	runs, inputs = map[string]bool{}, map[string]bool{}
	for i := range live {
		if live[i].Kind == contract.MsgAgent && live[i].RunID != "" {
			runs[live[i].RunID] = true
		}
		if live[i].RecordID != "" {
			inputs[live[i].RecordID] = true
		}
	}
	return runs, inputs
}

// recordedAnswer is a run's result as a transcript line. Its id is derived from
// the run id, so re-reading the same thread cannot produce duplicate-looking
// lines with shifting ids.
func recordedAnswer(thread string, r *kernel.Run) contract.Message {
	at := r.FinishedAt
	if at == "" {
		at = r.StartedAt
	}
	return contract.Message{ID: "run:" + r.RunID, Thread: thread, Kind: contract.MsgAgent, Text: r.Result, At: at, RunID: r.RunID}
}

// markInternalRounds flags, on every message in out, the run whose entire
// durable Inputs are a causedBy member reaching back up (coordination-loop)
// — nothing a human or an external signal triggered. Matched by runID so a
// message still sitting in the live buffer is flagged exactly like one
// reconstructed here, instead of reading as unread until the buffer evicts
// it: a coordinator conversation with one real exchange and a dozen
// internal member round-trips must not count as a dozen unread messages
// (CountUnread skips InternalRound the same way it already skips an ack).
func markInternalRounds(out []contract.Message, runs []kernel.Run) {
	internalRound := map[string]bool{}
	for i := range runs {
		if isInternalRound(&runs[i]) {
			internalRound[runs[i].RunID] = true
		}
	}
	if len(internalRound) == 0 {
		return
	}
	for i := range out {
		if internalRound[out[i].RunID] && out[i].RunID != "" {
			out[i].InternalRound = true
		}
	}
}

// isInternalRound: every recorded input of the run is a member reaching back up.
// A run that predates recorded Inputs is never flagged, never hidden.
func isInternalRound(r *kernel.Run) bool {
	if len(r.Inputs) == 0 {
		return false
	}
	for _, in := range r.Inputs {
		if in.Origin != kernel.OriginMember {
			return false
		}
	}
	return true
}

// recordedMessage renders one recorded input as a transcript line.
//
// The speaker is named for a READER: whoever sent it when a sender is known,
// and otherwise the surface it came from. An internal kind identifier is never
// shown as somebody's name.
//
// Which bubble it is follows from WHERE it entered, the same fact the delivery
// rule reads: this console's own surface means somebody typed it here, another
// surface means somebody else's words, and no surface at all means an event —
// an alert, a job tick, a posted task — that no person typed anywhere.
func recordedMessage(thread, ownChannel string, in kernel.RecordedInput, conv contract.Summary) contract.Message {
	msg := contract.Message{
		ID: "input:" + in.ID, Thread: thread, Text: in.Text, At: in.ReceivedAt,
		RecordID: in.ID,
	}
	if in.Truncated {
		msg.Text += "\n\n_…truncated — the full payload is not kept in the conversation record._"
	}
	switch {
	case in.Origin == kernel.OriginManager:
		// THE MANAGER'S OWN HAND, rebuilt (coordinator-move-per-turn). Before
		// the surface rule, which would read Surface == "" and rebuild the
		// OPENING signal's card — its title, its source — over text no
		// SignalSource sent. Shown like a signal, attributed to the manager,
		// and the text stays inline: it is the hand-back a person is meant to
		// read, not an event document to fold (SignalPayload says the same of
		// the live card). The record keeps no rule name, so the rebuilt head
		// carries the attribution alone.
		msg.Kind, msg.Sender = contract.MsgSignal, kernel.OriginManager
		msg.Text = recordedManagerCard(msg.Text)
	case in.Surface == "":
		msg.Kind = contract.MsgSignal
		// A REBUILT SIGNAL IS STILL A CARD.
		//
		// The live path composes one from the op's structured fields; the record
		// keeps only the payload text, so a reopened conversation showed a raw
		// JSON document as prose. What the CR still knows — the title and the
		// source that opened it — rebuilds the head, and the payload moves into
		// the field the browser already folds.
		msg.Text, msg.Payload = recordedSignalCard(conv), signalPayload(in)
		// Same limitation recordedSignalCard's labels already carry: this is
		// the OPENING signal's severity, not this specific recurrence's own —
		// kernel.RecordedInput (status.runs[].inputs[]) keeps no per-input severity,
		// same as it keeps no per-input labels. A card rebuilt after a
		// restart can show a stale rating for a recurrence that escalated.
		msg.Severity = conv.SignalSeverity
	case ownChannel != "" && in.Surface == ownChannel:
		msg.Kind, msg.Sender = contract.MsgLocal, in.Sender
	default:
		msg.Kind = contract.MsgRelay
		msg.Sender = in.Surface
		if in.Sender != "" {
			msg.Sender = in.Surface + "/" + in.Sender
		}
	}
	return msg
}

// sortByTime orders a thread oldest-first.
//
// STABLE, and unparseable timestamps keep their relative position rather than
// being shuffled to one end: a message with a missing time is still a message,
// and moving it would be a second bug wearing the first one's clothes.
func sortByTime(msgs []contract.Message) {
	sort.SliceStable(msgs, func(i, j int) bool {
		ti, oki := ParseAt(msgs[i].At)
		tj, okj := ParseAt(msgs[j].At)
		if !oki || !okj {
			return false // treat as equal; SliceStable keeps the original order
		}
		return ti.Before(tj)
	})
}

func ParseAt(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// recordedSignalCard rebuilds an event card from what the CONVERSATION records.
//
// It is the same card the live path composes, because the same facts are now on
// the CR: the source and the labels used to live only on things built to be
// pruned — `spec.inputs[].origin` and the ConversationInput — so a reopened
// conversation lost its source and its whole label table.
func recordedSignalCard(conv contract.Summary) string {
	var parts []string
	if conv.Title != "" {
		parts = append(parts, "**"+conv.Title+"**")
	}
	var from []string
	if conv.Source != "" {
		from = append(from, "**Source** `"+conv.Source+"`")
	}
	if conv.Pipeline != "" {
		from = append(from, "**Pipeline** `"+conv.Pipeline+"`")
	}
	if conv.Coordinator != "" {
		from = append(from, "**Coordinator** `"+conv.Coordinator+"`")
	}
	if len(from) > 0 {
		parts = append(parts, strings.Join(from, " · "))
	}
	// LABELS AS A TABLE, dropping any the card already states — the same rule
	// the live card uses, so the two do not diverge in what they show.
	shown := map[string]bool{conv.Source: true, conv.Pipeline: true}
	for _, w := range strings.Fields(strings.ReplaceAll(conv.Title, ":", " ")) {
		shown[w] = true
	}
	if rows := labelRows(&contract.OpMessage{Labels: conv.SignalLabels}, shown); len(rows) > 0 {
		parts = append(parts, "| label | value |\n|---|---|\n"+strings.Join(rows, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// recordedManagerCard rebuilds a manager-origin input's card from the record:
// the same head the live path composes (Render, OriginKind "manager") minus the
// rule name the record does not keep, then the manager's own text inline.
func recordedManagerCard(text string) string {
	head := "**From** `" + kernel.OriginManager + "`"
	if text == "" {
		return head
	}
	return head + "\n\n" + text
}

// signalPayload is the recorded event document, carried apart from the card so
// the browser can collapse it — the same shape the live path produces.
func signalPayload(in kernel.RecordedInput) string {
	body := strings.TrimSpace(in.Text)
	if in.Truncated {
		body += "\n\n…truncated — the full payload is not kept in the conversation record."
	}
	return body
}
