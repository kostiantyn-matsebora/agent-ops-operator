package domain

import (
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Basis is everything a conversation's summary is read against besides the
// conversation itself: the wiring it is attributed through, the console channel
// and the asking reader, and the live buffer an unread count merges with.
type Basis struct {
	Pipelines, Coordinators []*kernel.Object
	// Channel is the console Channel this surface serves, "" when none.
	Channel string
	// Reader is the opaque per-person key, "" for the channel-wide answer.
	Reader string
	// Live reads a thread's live buffer; nil reads none, so a pure CR-derived
	// row stays testable with no buffer at all.
	Live func(thread string) []contract.Message
}

// readReportTime is what reporting a conversation read sends: the newest
// counted message's own time, or the conversation's activity time where that
// is later (design D-D). Never a locally generated "now" — both halves are
// read off the conversation's own state.
//
// Falls back to sortKey() when there is no counted message yet to read a
// time from — the conversation predates a message, or carries none on this
// console's thread at all — which is exactly what reporting read against
// this conversation did before counted messages existed.
func ReadReportTime(s contract.Summary) string {
	newest, ok := ParseAt(s.LastMessageAt)
	if !ok {
		return SortKey(s)
	}
	if act, ok := ParseAt(s.LastActivity); ok && act.After(newest) {
		return s.LastActivity
	}
	return s.LastMessageAt
}

// RewindTarget is what "mark unread" (design D-E) asks the manager to set the
// reader's own watermark to: just before the newest counted message, so that
// message counts again and nothing earlier does.
//
// Absent when there is no counted message to rewind to — mark unread has
// nothing to offer a conversation nobody has to read yet.
func RewindTarget(s contract.Summary) (string, bool) {
	newest, ok := ParseAt(s.LastMessageAt)
	if !ok {
		return "", false
	}
	return newest.Add(-time.Nanosecond).Format(time.RFC3339Nano), true
}

// Summarize projects one Conversation for the browser. Basis.Live is nilable
// so pure CR-derived fields stay testable with no live buffer at all — a row
// with no console thread never reads it either.
func Summarize(obj *kernel.Object, b Basis) contract.Summary {
	v := kernel.ConversationView(obj)
	s := contract.Summary{
		Name: obj.Metadata.Name, UID: obj.Metadata.UID, Title: v.Spec.Title,
		Profile: v.Spec.ProfileRef.Name, Pipeline: kernel.AttributePipeline(obj, b.Pipelines),
		Coordinator: kernel.AttributeCoordinator(obj, b.Coordinators),
		Source:      signalSource(v), SignalLabels: signalLabels(v),
		SignalSeverity: signalSeverity(v),
		Phase:          v.Status.Phase, Inflight: v.Status.Inflight, Runs: v.Status.Runs,
		Threads: v.Status.Threads, RuntimePod: v.Status.RuntimePod,
		LastActivity: v.Status.LastActivity, Created: obj.Metadata.CreationTimestamp,
		Queued:      len(v.Spec.Inputs),
		Toolsets:    v.Spec.Toolsets.Names(),
		MCPConfigs:  v.Spec.MCPConfigs.Names(),
		Deleting:    obj.Metadata.DeletionTimestamp != "",
		CausedBy:    v.Spec.CausedBy,
		Budget:      v.Status.Budget,
		EscalatedAt: v.Status.EscalatedAt,
		CloseReason: v.Status.CloseReason,
		Brief:       v.Status.Brief,
		Presence:    v.Status.Inflight != nil,
		Mine: b.Reader != "" && v.Spec.OriginReader != nil &&
			v.Spec.OriginReader.Channel == b.Channel && v.Spec.OriginReader.Key == b.Reader,
	}
	// RunCount is set HERE, not only on the list path: the detail view carries
	// Runs too, and a summary that reported 0 runs beside a populated list was
	// exactly the kind of small lie a live payload makes obvious.
	s.RunCount = len(v.Status.Runs)
	if n := len(v.Status.Runs); n > 0 && v.Status.Runs[n-1].Status != "succeeded" {
		s.Errored = true
	}
	s.Blocked = blockedReason(v)
	s.AgeSeconds = ageSeconds(time.Now(), SortKey(s))
	joinConsoleThread(&s, v, b.Channel, b.Reader)
	// Unreadness is a property of the CONSOLE's own thread, and only of it: a
	// conversation this console merely observes carries no watermark and has
	// no standing to call anything new.
	if s.Joined {
		applyUnread(&s, v, b.Channel, b.Live)
	}
	return s
}

// blockedReason reads the RuntimeStarted=False condition, the last one wins.
func blockedReason(v kernel.ConvView) *contract.BlockedReason {
	var blocked *contract.BlockedReason
	for _, c := range v.Status.Conditions {
		if c.Type == "RuntimeStarted" && c.Status == "False" {
			blocked = &contract.BlockedReason{
				Reason: c.Reason, Detail: c.Message,
				Storage: c.Reason == "VolumeUnavailable" || c.Reason == "StorageUnavailable",
			}
		}
	}
	return blocked
}

// joinConsoleThread records the console's own thread binding, when there is one.
func joinConsoleThread(s *contract.Summary, v kernel.ConvView, consoleChannel, reader string) {
	if consoleChannel == "" {
		return
	}
	for _, t := range v.Status.Threads {
		if t.Channel == consoleChannel {
			s.Joined = true
			s.ConsoleThread = t.ThreadID
			s.ReadAt = t.Watermark(reader)
		}
	}
}

// applyUnread counts what the console thread holds past the reader's watermark.
func applyUnread(s *contract.Summary, v kernel.ConvView, consoleChannel string, liveOf func(string) []contract.Message) {
	var live []contract.Message
	if liveOf != nil {
		live = liveOf(s.ConsoleThread)
	}
	merged := MergeTranscript(s.ConsoleThread, consoleChannel, live, v.Status.Runs, *s)
	count, newest, hasNewest := CountUnread(merged, s.ReadAt)
	s.UnreadCount = count
	s.Unread = count > 0
	if hasNewest {
		s.LastMessage = &contract.LastMessage{Kind: newest.Kind, Sender: newest.Sender, Text: newest.Text}
		s.LastMessageAt = newest.At
	}
}

// sortKey orders the listing newest-activity-first. lastActivity is the field
// that matters when thousands of conversations exist; creation timestamp is
// the fallback for ones that never ran.
func SortKey(s contract.Summary) string {
	if s.LastActivity != "" {
		return s.LastActivity
	}
	return s.Created
}

// UnjoinedPipelines lists the pipelines whose channels[] does not include the
// console channel — the ones a user must edit to watch conversations live.
// The console reports them; it never edits a Pipeline.
func UnjoinedPipelines(pipelines []*kernel.Object, consoleChannel string) []string {
	var out []string
	for _, p := range pipelines {
		spec := kernel.Decode[kernel.PipelineSpec](p.Spec)
		joined := false
		for _, ref := range spec.ChannelRefs {
			if ref.Name == consoleChannel {
				joined = true
			}
		}
		if !joined {
			out = append(out, p.Metadata.Name)
		}
	}
	return out
}

// signalSource is the SignalSource that opened a conversation, or "" when it
// was started by a channel or predates the field.
func signalSource(v kernel.ConvView) string {
	if v.Spec.Signal == nil || v.Spec.Signal.SourceRef == nil {
		return ""
	}
	return v.Spec.Signal.SourceRef.Name
}

// signalLabels are the originating signal's labels, or nil.
func signalLabels(v kernel.ConvView) map[string]string {
	if v.Spec.Signal == nil {
		return nil
	}
	return v.Spec.Signal.Labels
}

// signalSeverity is the severity the signal that opened this conversation
// carried, or "" when it carried none, or when there is no signal at all.
func signalSeverity(v kernel.ConvView) string {
	if v.Spec.Signal == nil {
		return ""
	}
	return v.Spec.Signal.Severity
}

// ageSeconds is how old stamp is at now, 0 for none or one that does not parse.
func ageSeconds(now time.Time, stamp string) float64 {
	if stamp == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		if t, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
			return 0
		}
	}
	return max(0, now.Sub(t).Seconds())
}
