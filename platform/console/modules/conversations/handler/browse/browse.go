// Package browse is the conversations module's read use cases: the list, one
// conversation's view and detail, its graph, the console channel's general feed,
// the origination sources and the composer's vocabulary.
package browse

import (
	"context"
	"sort"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// Cluster is the read of the cached objects.
type Cluster interface {
	List(kind string) []*kernel.Object
	Get(kind, name string) *kernel.Object
}

// Transcripts is the read of the live buffers.
type Transcripts interface {
	Thread(thread string) []contract.Message
	Archived(thread string) bool
}

// Activity is the read of one conversation's windowed events.
type Activity interface {
	ForConversation(name string) []kernel.ActivityEvent
}

// Channels is the read of the console channel.
type Channels interface {
	Primary() string
	Names() []string
	WritesAllowed() bool
}

// Vocabulary is the manager's list of what a person may type.
type Vocabulary interface {
	Fetch(ctx context.Context) (channelclient.Vocabulary, error)
}

// Originator names the SignalSource the console starts conversations from.
type Originator interface {
	Available() bool
	Source() string
}

// Handler answers every read of the module.
type Handler struct {
	cluster     Cluster
	transcripts Transcripts
	activity    Activity
	channels    Channels
	vocabulary  Vocabulary
	originator  Originator
	adapterName string
	kinds       []string
}

// Deps are what New composes the handler over.
type Deps struct {
	Cluster     Cluster
	Transcripts Transcripts
	Activity    Activity
	Channels    Channels
	Vocabulary  Vocabulary
	Originator  Originator
	AdapterName string
	// Kinds are the authored kinds whose declared icons the vocabulary carries.
	Kinds []string
}

// New builds the handler.
func New(d Deps) *Handler {
	return &Handler{
		cluster: d.Cluster, transcripts: d.Transcripts, activity: d.Activity, channels: d.Channels,
		vocabulary: d.Vocabulary, originator: d.Originator, adapterName: d.AdapterName, kinds: d.Kinds,
	}
}

// basis is what a summary is read against, for one asking reader.
func (h *Handler) basis(reader string) domain.Basis {
	return domain.Basis{
		Pipelines: h.cluster.List(kernel.KindPipelines), Coordinators: h.cluster.List(kernel.KindCoordinators),
		Channel: h.channels.Primary(), Reader: reader, Live: h.transcripts.Thread,
	}
}

// Row projects one conversation into the row its listing shows. Run history is
// dropped exactly as the listing drops it: a result is a whole agent message,
// and a delta carrying thousands of them would be heavier than the re-fetch it
// replaces.
func (h *Handler) Row(obj *kernel.Object, reader string) contract.Summary {
	s := domain.Summarize(obj, h.basis(reader))
	domain.NameTheParent(&s, domain.NamesByID(h.cluster.List(kernel.KindConversations)))
	s.RunCount = len(s.Runs)
	s.Runs = nil
	return s
}

// View projects one conversation into what its page shows, minus the transcript
// and the activity events, which arrive on streams of their own. The stream
// sends this on a change, so a browser holding the page writes the new phase,
// run and bindings straight in.
func (h *Handler) View(obj *kernel.Object, reader string) contract.View {
	summary := domain.Summarize(obj, h.basis(reader))
	domain.NameTheParent(&summary, domain.NamesByID(h.cluster.List(kernel.KindConversations)))
	// Per-run model and tool-call diagnostics, derived here so the STREAMED view
	// carries them exactly as the snapshot does.
	summary.Runs = domain.AttachRunCalls(summary.Runs, h.activity.ForConversation(obj.Metadata.Name))
	// Archived is read from the CONVERSATION's phase first, then from this
	// console's transcript state: the CR is the source of truth and survives a
	// restart, the flag only covers a thread archived before the phase moved.
	archived := domain.IsPhase(obj, domain.PhaseClosed)
	if summary.ConsoleThread != "" {
		archived = archived || h.transcripts.Archived(summary.ConsoleThread)
	}
	view := contract.View{Conversation: summary, Object: obj, YAML: kernel.ObjectYAML(obj), Archived: archived}
	if pod := h.cluster.Get(kernel.KindPods, summary.RuntimePod); pod != nil {
		ps := kernel.Decode[kernel.PodStatusView](pod.Status)
		view.RuntimePodStatus = &contract.RuntimePodStatus{
			Phase: ps.Phase, Problem: kernel.PodProblem(ps), Node: kernel.Decode[kernel.PodSpecView](pod.Spec).NodeName,
		}
	}
	if !summary.Joined {
		view.JoinHint = domain.JoinHint(summary, h.channels.Primary(), h.adapterName)
	}
	return view
}

// Detail answers one conversation's page: its view, the transcript and the
// activity events of its runs. The transcript is the live buffer MERGED with the
// durable record, ALWAYS, and never gated on holding a console thread: a root's
// triggering signal and its reasoning turns exist only in status.runs[], and
// the merge derives them from there with no live buffer.
func (h *Handler) Detail(name, reader string) (contract.Detail, bool) {
	obj := h.cluster.Get(kernel.KindConversations, name)
	if obj == nil {
		return contract.Detail{}, false
	}
	view := h.View(obj, reader)
	var live []contract.Message
	if view.Conversation.ConsoleThread != "" {
		live = h.transcripts.Thread(view.Conversation.ConsoleThread)
	}
	transcript := domain.MergeTranscript(view.Conversation.ConsoleThread, h.channels.Primary(), live, view.Conversation.Runs, view.Conversation)
	return contract.Detail{View: view, Transcript: transcript, Events: events(h.activity, name)}, true
}

// Graph answers one conversation's forensic graph.
func (h *Handler) Graph(name string) (contract.Graph, bool) {
	obj := h.cluster.Get(kernel.KindConversations, name)
	if obj == nil {
		return contract.Graph{}, false
	}
	g := domain.BuildGraph(h.cluster, obj)
	g.Events = events(h.activity, name)
	return g, true
}

// ChannelFeed serves the console channel's GENERAL feed: a thread-less `send`
// the manager fanned out with no conversation behind it. Merged across EVERY
// served channel, since a thread-less send can land on any of them. No durable
// record backs this feed, so the live buffer IS the whole answer.
func (h *Handler) ChannelFeed() contract.ChannelFeed {
	messages := []contract.Message{} //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, name := range h.channels.Names() {
		messages = append(messages, h.transcripts.Thread("channel:"+name)...)
	}
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].At < messages[j].At })
	return contract.ChannelFeed{Channel: h.channels.Primary(), Messages: messages}
}

// Sources describes the one SignalSource the console originates from.
func (h *Handler) Sources() contract.Sources {
	out := contract.Sources{Sources: []contract.OriginationSource{}, CanOriginate: h.originator.Available(), WriteEnabled: h.channels.WritesAllowed()}
	if h.originator.Available() {
		name := h.originator.Source()
		out.Sources = append(out.Sources, domain.OriginationSourceOf(name,
			h.cluster.Get(kernel.KindSignalSources, name), h.cluster.List(kernel.KindPipelines)))
	}
	return out
}

// Vocabulary lists what a message can address, for the composer typeahead.
//
// PROJECTED FROM THE MANAGER'S OWN VOCABULARY, not walked from the Pipeline
// cache a second time: the typeahead here and a chat transport's command menu
// answer the same question, and two derivations of one fact drift. Only when the
// manager is unreachable does it fall back to the Ready Pipelines this console
// holds. The listing is ADVISORY: a stale entry yields an addressed message to
// an unknown pipeline, which the router already answers.
func (h *Handler) Vocabulary(ctx context.Context) contract.Vocabulary {
	if v, err := h.vocabulary.Fetch(ctx); err == nil {
		out := make([]contract.Entry, 0, len(v.Entries))
		for _, e := range v.Entries {
			out = append(out, contract.Entry{
				Kind: e.Kind, Name: e.Name, Description: e.Description,
				Icon: e.Icon, Position: e.Position, Profile: e.Profile,
			})
		}
		domain.SortEntries(out)
		return contract.Vocabulary{Entries: out, Revision: v.Revision, Icons: h.entityIcons()}
	}
	out := domain.ReadyPipelineEntries(h.cluster.List(kernel.KindPipelines))
	domain.SortEntries(out)
	return contract.Vocabulary{Entries: out, Icons: h.entityIcons()}
}

// Summary projects one conversation as the list does, runs kept, for a caller
// that needs the read watermark and rewind target off the summary.
func (h *Handler) Summary(obj *kernel.Object, reader string) contract.Summary {
	return domain.Summarize(obj, h.basis(reader))
}

// ReadTime is the watermark reporting a conversation read sends for reader, ""
// when this console holds no thread on it: read off the conversation's own
// state, never a locally generated "now".
func (h *Handler) ReadTime(obj *kernel.Object, reader string) string {
	s := h.Summary(obj, reader)
	if s.ConsoleThread == "" {
		return ""
	}
	return domain.ReadReportTime(s)
}

// events is a conversation's windowed events, never nil: the browser reads an
// array, and an absent one would arrive as null.
func events(a Activity, name string) []kernel.ActivityEvent {
	if ev := a.ForConversation(name); ev != nil {
		return ev
	}
	return []kernel.ActivityEvent{}
}
