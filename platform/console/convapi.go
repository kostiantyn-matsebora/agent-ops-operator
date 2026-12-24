package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// The conversations surface: a filterable list, a full detail view, the
// per-conversation graph and sequence, origination, and replies.

// sanitizeLog strips CR/LF from an error's text before it reaches a log line
// -- gosecurity:S5145's ask, since an error here can carry user-controlled
// content (a task's text, a manager-relayed reason) that could otherwise
// forge a second log line. strings.ReplaceAll on each of \n and \r, chained,
// is the rule's own documented compliant pattern -- a strings.Map closure is
// not reliably recognized as breaking the taint by the analyzer, even though
// it removes strictly more.
func sanitizeLog(err error) string {
	return strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\n", "_"), "\r", "_")
}

// ConversationFilter is the server-side filter set. Filtering happens HERE, not
// in the browser: an event storm makes thousands of conversations, and shipping
// them all so the client can hide most is how a viewer becomes an API-server
// problem.
type ConversationFilter struct {
	Phase    string
	Pipeline string
	Profile  string
	Channel  string
	Errored  bool
	// Unread narrows to conversations whose console thread carries a
	// counted-kind message (signal, agent, relay) after the reader's
	// watermark. Evaluated server-side like every other filter, so a
	// narrowed list still reports a correct total and pages correctly.
	Unread bool
	// Mine narrows to conversations the requesting reader themselves started
	// (ConversationSummary.Mine).
	Mine   bool
	MaxAge float64 // seconds; 0 = no bound
	Search string
}

func (f ConversationFilter) matches(s ConversationSummary, now float64) bool {
	switch {
	case f.Phase != "" && !strings.EqualFold(s.Phase, f.Phase):
		return false
	case f.Pipeline != "" && s.Pipeline != f.Pipeline:
		return false
	case f.Profile != "" && s.Profile != f.Profile:
		return false
	case f.Search != "" && !strings.Contains(strings.ToLower(s.Name+" "+s.Title), strings.ToLower(f.Search)):
		return false
	}
	if f.Channel != "" {
		bound := false
		for _, t := range s.Threads {
			if t.Channel == f.Channel {
				bound = true
			}
		}
		if !bound {
			return false
		}
	}
	if f.Errored && !s.Errored {
		return false
	}
	if f.Unread && !s.Unread {
		return false
	}
	if f.Mine && !s.Mine {
		return false
	}
	if f.MaxAge > 0 && s.AgeSeconds > f.MaxAge {
		return false
	}
	return true
}

func parseFilter(r *http.Request) ConversationFilter {
	q := r.URL.Query()
	f := ConversationFilter{
		Phase: q.Get(paramPhase), Pipeline: q.Get(paramPipeline), Profile: q.Get(paramProfile),
		Channel: q.Get(paramChannel), Search: q.Get(paramSearch),
	}
	f.Errored, _ = strconv.ParseBool(q.Get(paramErrored))
	f.Unread, _ = strconv.ParseBool(q.Get(paramUnread))
	f.Mine, _ = strconv.ParseBool(q.Get(paramMine))
	if v, err := strconv.ParseFloat(q.Get(paramMaxAgeSeconds), 64); err == nil {
		f.MaxAge = v
	}
	return f
}

// conversationPageSize bounds one page — counted in TREES (a root with every
// conversation under it), never in rows: a page cut at N rows separated a
// coordinator from the members the list draws beneath it.
const conversationPageSize = 50

// parsePaging reads the page window: limit (1..500, default one page) and a
// non-negative offset.
func parsePaging(q url.Values) (limit, offset int) {
	limit = conversationPageSize
	if n, err := strconv.Atoi(q.Get(paramLimit)); err == nil && n > 0 && n <= 500 {
		limit = n
	}
	offset, _ = strconv.Atoi(q.Get(paramOffset))
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func (a *API) handleConversations(w http.ResponseWriter, r *http.Request) {
	filter := parseFilter(r)
	limit, offset := parsePaging(r.URL.Query())

	pipelines := a.cache.List(kindPipelines)
	coordinators := a.cache.List(kindCoordinators)
	consoleChannel := a.adapter.PrimaryChannel()
	// Unreadness is answered for WHOEVER IS ASKING. With no salt projected, or
	// under a shared token, this is "" and every viewer gets the channel-wide
	// answer — which is the behaviour before per-identity marks existed.
	reader := a.adapter.ReaderKey(Identity(r))
	var all []ConversationSummary
	parents := map[string]string{}
	scopes := map[string]int{}
	convs := a.cache.List(kindConversations)
	ids := conversationNamesByID(convs)
	for _, o := range convs {
		s := summarize(o, pipelines, coordinators, consoleChannel, reader, a.transcripts)
		nameTheParent(&s, ids)
		s.RunCount = len(s.Runs)
		// Run history is DROPPED from list rows: a result is a whole agent
		// message, and thousands of them do not belong in a listing.
		s.Runs = nil
		// Counted BEFORE the filter, always: a count that moved because the
		// view narrowed would let a filter hide a backlog without saying so.
		accumulateScopeCounts(scopes, s)
		if s.CausedBy != nil {
			parents[s.Name] = s.CausedBy.Parent
		}
		if filter.matches(s, 0) {
			all = append(all, s)
		}
	}
	// newest activity first — the only ordering that stays useful at thousands
	sort.Slice(all, func(i, j int) bool { return all[i].sortKey() > all[j].sortKey() })

	total := len(all)
	// unreadTotal IS scopes["open"] — the navigation rail's badge and the
	// Inbox's own Open row read the same number, computed once.
	unreadTotal := scopes["open"]
	// count-only: the navigation badge wants the number, not a page of rows it
	// would immediately throw away. The inbox's per-scope badges ride along —
	// same reasoning as unreadTotal: computed over every conversation, never
	// narrowed by the filter this same request may also carry.
	if ok, _ := strconv.ParseBool(r.URL.Query().Get(paramCount)); ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"items": []ConversationSummary{}, "total": total,
			"unreadTotal": unreadTotal,
			"offset":      0, "limit": 0, "scopes": scopes,
		})
		return
	}
	page := pageByTree(all, parents, offset, limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"items": page, "total": total, "offset": offset, "limit": limit,
		"unreadTotal": unreadTotal,
		// facets let the UI build filter dropdowns from what EXISTS rather than
		// from a hardcoded list that drifts from the cluster
		"facets": a.conversationFacets(),
	})
}

// isMember reports whether s was itself invoked as a causedBy member — it
// binds no console thread and no conversation-level action of its own
// (docs/console.md), and the only way to reach it is through its root's
// tree, never a sidebar count on its own. `total`/`items` still carry every
// member (ChatView.tsx's withTreeContext rebuilds the tree client-side from
// the full flat page), so this only ever excludes a member from a COUNT,
// never from the list a count is meant to describe.
func isMember(s ConversationSummary) bool {
	return s.CausedBy != nil && s.CausedBy.Parent != ""
}

// memberParent reads obj's own spec.causedBy.parent directly off cached CR
// state, never off the client — the server SHALL NOT trust the view. Returns
// "" for a root. closeOne and deleteOne use this to refuse a close/delete
// named directly against a member: it binds no console thread and no
// conversation-level action of its own (isMember's reasoning above), so the
// only correct target for either verb is the root it names.
func memberParent(obj *Object) string {
	if causedBy := conversationView(obj).Spec.CausedBy; causedBy != nil {
		return causedBy.Parent
	}
	return ""
}

// accumulateScopeCounts folds every row into the inbox's Open, Working,
// Mine, Errored, Closed and per-Pipeline/Coordinator badges.
//
// Every scope is an UNREAD count. Open and every scope but Closed also
// require phase≠Closed, ANDed with their own further predicate — ownership,
// error state or wiring — matching ChatView.tsx's TREE_PREDICATE exactly.
// Closed is the mirror image: unread roots with phase=Closed. A read
// conversation never inflates any of them, including Closed — the archive
// badge promises exactly the unread rows its own list highlights, same as
// every other scope.
//
// A member never counts, in any scope — isMember's own reasoning (it binds
// no console thread of its own, so a sidebar count describing "something to
// look at" can never be about one).
func accumulateScopeCounts(scopes map[string]int, s ConversationSummary) {
	if isMember(s) || !s.Unread {
		return
	}
	if strings.EqualFold(s.Phase, "Closed") {
		scopes["closed"]++
		return
	}
	scopes["open"]++
	if strings.EqualFold(s.Phase, "Working") {
		scopes["working"]++
	}
	if s.Mine {
		scopes["mine"]++
	}
	if s.Errored {
		scopes["errored"]++
	}
	if s.Coordinator != "" {
		scopes[s.Coordinator]++
	}
	if s.Pipeline != "" {
		scopes[s.Pipeline]++
	}
}

func (a *API) conversationFacets() map[string][]string {
	phases, profiles, pipelines, channels := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	pipelineObjs := a.cache.List(kindPipelines)
	for _, o := range a.cache.List(kindConversations) {
		v := conversationView(o)
		if v.Status.Phase != "" {
			phases[v.Status.Phase] = true
		}
		if v.Spec.ProfileRef.Name != "" {
			profiles[v.Spec.ProfileRef.Name] = true
		}
		if p := AttributePipeline(o, pipelineObjs); p != "" {
			pipelines[p] = true
		}
		for _, t := range v.Status.Threads {
			channels[t.Channel] = true
		}
	}
	return map[string][]string{
		"phase": sortedKeys(phases), "profile": sortedKeys(profiles),
		"pipeline": sortedKeys(pipelines), "channel": sortedKeys(channels),
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (a *API) handleConversation(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue(pathName)
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: "conversation " + name + " not found"})
		return
	}
	out := a.ConversationView(obj, a.adapter.ReaderKey(Identity(r)))
	summary := out["conversation"].(ConversationSummary)
	// Same activity window ConversationView already derived the runs' turns/
	// toolCalls from, re-fetched here only because "events" is also a top-level
	// field of this response.
	events := a.activity.ForConversation(name)
	var messages []Message
	if summary.ConsoleThread != "" {
		messages = a.transcripts.Thread(summary.ConsoleThread)
	}
	// MERGE with the durable record, ALWAYS — never gated on having a console
	// thread. A Coordinator's own channelRefs now bind into its root
	// unconditionally at creation (claimant.go), same as a Pipeline's, but an
	// install's wiring may still declare no console channel at all — so
	// gating this on ConsoleThread left that root's transcript permanently
	// empty whenever this console wasn't one of the bound channels: the
	// triggering signal and its own reasoning turns exist only in
	// `summary.Runs`, and mergeTranscript derives them from there with no
	// live buffer needed. This was item #15 — a coordinator's transcript
	// showed nothing but member-invocation cards.
	messages = mergeTranscript(summary.ConsoleThread, a.adapter.PrimaryChannel(), messages, summary.Runs, summary)
	out["transcript"] = messages
	out["events"] = events
	writeJSON(w, http.StatusOK, out)
}

// handleChannelFeed serves the console channel's GENERAL feed — a thread-less
// `send` the manager fanned out with no conversation behind it (an /agents
// listing reply, say). The adapter already parks these on the `channel:<name>`
// pseudo-thread rather than dropping them; this is what reads that thread
// back, mirroring Telegram's general topic.
//
// Merged across EVERY served channel, not just the primary one: a console
// instance can serve more than one Channel CR (refreshChannels keeps one
// pseudo-thread per name), and a thread-less send can land on any of them.
// Reading only the primary's would silently drop exactly what this feed
// exists to stop dropping.
//
// No durable record backs this feed — unlike a conversation's transcript,
// there is no Conversation CR to merge against, so the live buffer IS the
// whole answer and a console restart loses it like any other transcript.
func (a *API) handleChannelFeed(w http.ResponseWriter, r *http.Request) {
	channel := a.adapter.PrimaryChannel()
	messages := []Message{}
	for _, name := range a.adapter.ChannelNames() {
		if thread := a.transcripts.Thread("channel:" + name); len(thread) > 0 {
			messages = append(messages, thread...)
		}
	}
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].At < messages[j].At })
	writeJSON(w, http.StatusOK, map[string]any{"channel": channel, "messages": messages})
}

// ConversationView projects one conversation into what its page shows, MINUS
// the two parts that arrive on streams of their own: the transcript, which the
// message events append to, and the activity events.
//
// The stream sends this on a conversations delta, so a browser holding the page
// writes the new phase, run and bindings straight in. Splitting the transcript
// out is what keeps that cheap: a run advancing changes the object, and the
// answer it produced arrives once, as a message, rather than again inside every
// later delta.
func (a *API) ConversationView(obj *Object, reader string) map[string]any {
	summary := summarize(obj, a.cache.List(kindPipelines), a.cache.List(kindCoordinators), a.adapter.PrimaryChannel(), reader, a.transcripts)
	nameTheParent(&summary, conversationNamesByID(a.cache.List(kindConversations)))
	// Per-run model/tool-call diagnostics, derived here so the STREAMED view
	// carries them exactly as the REST snapshot does. This used to run only in
	// handleConversation, so the moment any delta touched an open
	// conversation — the ordinary mark-read on first open included — the
	// browser's merge (`{...prev, ...view}`) replaced the correct REST-fetched
	// turns/toolCalls with nothing.
	summary.Runs = attachRunCalls(summary.Runs, a.activity.ForConversation(obj.Metadata.Name))
	// Archived — "there is nothing here to reply to" — is read from the
	// CONVERSATION's phase first, and only then from this console's own
	// transcript state.
	//
	// The transcript flag is set when a close-topic op is handled and lives in
	// memory for one console session. That was sufficient while closing DELETED
	// the conversation: the row disappeared, so nothing had to survive a
	// restart. Closing is now a state the object keeps, and a console restart
	// wiped the flag off every closed conversation and put the composer back —
	// so a closed conversation looked typeable, and the manager answered each
	// message with "this conversation is closed".
	//
	// The CR is the source of truth and survives everything; the flag stays as
	// the transitional signal for a thread archived before the phase was
	// observed.
	archived := strings.EqualFold(summary.Phase, "Closed")
	if summary.ConsoleThread != "" {
		archived = archived || a.transcripts.Archived(summary.ConsoleThread)
	}
	out := map[string]any{
		"conversation": summary,
		"object":       obj,
		"yaml":         objectYAML(obj),
		// archived: a close-topic op ended this thread. The transcript stays
		// readable; there is just nothing left to reply to.
		"archived": archived,
	}
	if pod := a.cache.Get(kindPods, summary.RuntimePod); pod != nil {
		ps := decodeSpec[podStatusView](pod.Status)
		out["runtimePodStatus"] = map[string]any{
			"phase": ps.Phase, "problem": podProblem(ps), "node": decodeSpec[podSpecView](pod.Spec).NodeName,
		}
	}
	// When the console is NOT joined, say why and hand over the exact patch.
	// The console never edits a Pipeline — showing the edit is the answer.
	if !summary.Joined {
		out["joinHint"] = a.joinHint(summary)
	}
	return out
}

// ConversationRow projects one conversation into the row its listing shows.
//
// Run history is dropped exactly as the listing drops it: a result is a whole
// agent message, and a delta that carried thousands of them per change would be
// heavier than the re-fetch it replaces.
func (a *API) ConversationRow(obj *Object, reader string) ConversationSummary {
	s := summarize(obj, a.cache.List(kindPipelines), a.cache.List(kindCoordinators), a.adapter.PrimaryChannel(), reader, a.transcripts)
	nameTheParent(&s, conversationNamesByID(a.cache.List(kindConversations)))
	s.RunCount = len(s.Runs)
	s.Runs = nil
	return s
}

// joinHint explains why there is no composer and what to change.
func (a *API) joinHint(s ConversationSummary) map[string]string {
	consoleChannel := a.adapter.PrimaryChannel()
	if consoleChannel == "" {
		return map[string]string{
			"reason": "this console serves no Channel, so it can hold no thread",
			"fix":    "create a Channel with spec.adapter: " + a.adapterName,
		}
	}
	if s.Coordinator != "" {
		return map[string]string{
			"reason": "this console channel is not in the Coordinator's channelRefs, so no console thread was bound for this root",
			"fix":    "add " + consoleChannel + " to the channelRefs of the Coordinator " + s.Coordinator,
			"note":   "this affects NEW roots only — channels are snapshotted at creation",
		}
	}
	if s.Pipeline == "" {
		return map[string]string{
			"reason": "this conversation is not attributable to a pipeline (its bindings match none, or match several), " +
				"so there is no single wiring to patch",
			"fix": "add " + consoleChannel + " to the channelRefs of the Pipeline that originated it",
		}
	}
	return map[string]string{
		"reason": "the console Channel is not in this conversation's pipeline, so no console thread was created",
		"fix": "kubectl patch pipeline " + s.Pipeline + " --type=json -p " +
			`'[{"op":"add","path":"/spec/channelRefs/-","value":{"name":"` + consoleChannel + `"}}]'`,
		"note": "this affects NEW conversations only — bindings are materialized at creation",
	}
}

// ---- per-conversation graph ---------------------------------------------------

// ConversationGraph is the forensic view: what this conversation involved and
// what moved between those things.
type ConversationGraph struct {
	Topology
	Events []ActivityEvent `json:"events"`
	// Diverged reports that the attributed Pipeline's CURRENT wiring differs
	// from what this conversation recorded. The graph still shows what it RAN
	// with — that is the question a per-conversation graph exists to answer:
	// what could this agent reach when it did that?
	Diverged bool     `json:"diverged"`
	Pipeline string   `json:"pipeline,omitempty"`
	Drift    []string `json:"drift,omitempty"`
}

func (a *API) handleConversationGraph(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue(pathName)
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: "conversation " + name + " not found"})
		return
	}
	writeJSON(w, http.StatusOK, a.conversationGraph(obj))
}

// conversationGraph builds the elements from the Conversation's OWN recorded
// bindings, never from the Pipeline's current spec.
//
// This is the load-bearing choice. A Conversation snapshots what it
// materialized, so after a re-wire this graph still shows the capabilities that
// run actually had — and reports that the current wiring differs. Reading the
// live Pipeline instead would silently rewrite history, and the forensic value
// of a per-conversation graph is precisely that it does not.
func (a *API) conversationGraph(obj *Object) ConversationGraph {
	v := conversationView(obj)
	convID := nodeID(kindConversations, obj.Metadata.Name)
	g := ConversationGraph{}
	g.Nodes = []Node{{
		ID: convID, Kind: kindConversations, Name: obj.Metadata.Name,
		Health: HealthNone,
	}}
	g.Edges = []Edge{}

	addRef := func(kind, name, edgeKind string, from string) {
		if name == "" {
			return
		}
		id := nodeID(kind, name)
		if o := a.cache.Get(kind, name); o != nil {
			g.Nodes = append(g.Nodes, newNode(o))
		} else {
			// The object is GONE but the conversation recorded it. That is a
			// fact worth drawing, not an omission: the run used it.
			g.Nodes = append(g.Nodes, missingNode(kind, name))
		}
		g.Edges = append(g.Edges, Edge{From: from, To: id, Kind: edgeKind,
			Dangling: a.cache.Get(kind, name) == nil})
	}

	profile := v.Spec.ProfileRef.Name
	addRef(kindAgentProfiles, profile, "answers", convID)
	if prof := a.cache.Get(kindAgentProfiles, profile); prof != nil {
		runtime := decodeSpec[profileSpec](prof.Spec).RuntimeRef.Name
		if runtime == "" && a.cache.Get(kindAgentRuntimes, "default") != nil {
			runtime = "default"
		}
		addRef(kindAgentRuntimes, runtime, "uses", nodeID(kindAgentProfiles, profile))
	}
	for _, ref := range v.Spec.ChannelRefs {
		addRef(kindChannels, ref.Name, "posts", convID)
		if ch := a.cache.Get(kindChannels, ref.Name); ch != nil {
			if adapter := decodeSpec[servedSpec](ch.Spec).Adapter; adapter != "" {
				addRef(kindChannelAdapters, adapter, "served-by", nodeID(kindChannels, ref.Name))
			}
		}
	}
	// The capability layer the conversation MATERIALIZED — the whole reason this
	// graph is built from recorded bindings.
	for _, ref := range v.Spec.Toolsets.refs() {
		addRef(kindMCPToolsets, ref, "uses", convID)
	}
	for _, ref := range v.Spec.MCPConfigs.refs() {
		addRef(kindMCPConfigs, ref, "uses", convID)
	}
	if v.Status.RuntimePod != "" {
		if pod := a.cache.Get(kindPods, v.Status.RuntimePod); pod != nil {
			g.Nodes = append(g.Nodes, Node{
				ID: nodeID(kindPods, v.Status.RuntimePod), Kind: kindPods, Name: v.Status.RuntimePod,
				Health: podHealth(pod),
			})
			g.Edges = append(g.Edges, Edge{From: convID, To: nodeID(kindPods, v.Status.RuntimePod), Kind: "uses"})
		}
	}

	g.Events = a.activity.ForConversation(obj.Metadata.Name)
	g.Pipeline = AttributePipeline(obj, a.cache.List(kindPipelines))
	if g.Pipeline != "" {
		if p := a.cache.Get(kindPipelines, g.Pipeline); p != nil {
			g.Drift = wiringDrift(decodeSpec[pipelineSpec](p.Spec), v)
			g.Diverged = len(g.Drift) > 0
		}
	}
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	return g
}

func podHealth(pod *Object) Health {
	if podProblem(decodeSpec[podStatusView](pod.Status)) != "" {
		return HealthBad
	}
	return HealthOK
}

// wiringDrift lists the ways the pipeline's current spec differs from what the
// conversation recorded.
func wiringDrift(now pipelineSpec, conv convView) []string {
	var drift []string
	if now.ProfileRef.Name != conv.Spec.ProfileRef.Name {
		drift = append(drift, "profile: now "+now.ProfileRef.Name+", ran as "+conv.Spec.ProfileRef.Name)
	}
	if a, b := refNames(now.ChannelRefs), refNames(conv.Spec.ChannelRefs); !sameSet(a, b) {
		drift = append(drift, "channels: now ["+strings.Join(a, " ")+"], ran with ["+strings.Join(b, " ")+"]")
	}
	nowTools := []string{}
	if now.Toolsets != nil {
		nowTools = refNames(now.Toolsets.Refs)
	}
	if ran := conv.Spec.Toolsets.refs(); !sameOrder(nowTools, ran) {
		drift = append(drift, "toolsets: now ["+strings.Join(nowTools, " ")+"], ran with ["+strings.Join(ran, " ")+"]")
	}
	nowMCP := []string{}
	if now.MCPConfigs != nil {
		nowMCP = refNames(now.MCPConfigs.Refs)
	}
	if ran := conv.Spec.MCPConfigs.refs(); !sameOrder(nowMCP, ran) {
		drift = append(drift, "mcpConfigs: now ["+strings.Join(nowMCP, " ")+"], ran with ["+strings.Join(ran, " ")+"]")
	}
	return drift
}

func refNames(refs []Ref) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}

func sameOrder(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		seen[v]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

// ---- writes -------------------------------------------------------------------

// startRequest is POST /api/conversations. It names a SOURCE, never a pipeline:
// who answers is DECLARED by the Pipeline that claimed that source, which is
// the origination invariant's actual point. A pipeline field here would put the
// choice back in the caller's hands.
type startRequest struct {
	Source string `json:"source,omitempty"`
	Task   string `json:"task"`
}

func (a *API) handleStart(w http.ResponseWriter, r *http.Request) {
	var in startRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: `need {"task":"…"}`})
		return
	}
	if strings.TrimSpace(in.Task) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: "task is required"})
		return
	}
	if a.originator == nil {
		writeJSON(w, http.StatusConflict, map[string]string{
			fieldError: "this console holds no signal identity, so it cannot start conversations",
			"fix":      "declare a SignalAdapter with servedBy pointing at this ChannelAdapter, plus a SignalSource",
		})
		return
	}
	source := in.Source
	if source == "" {
		source = a.originator.Source()
	}
	if source != a.originator.Source() {
		// One console holds ONE signal identity, so it can originate from one
		// source. Naming another is refused rather than silently redirected.
		writeJSON(w, http.StatusBadRequest, map[string]string{
			fieldError: "this console originates only from source " + a.originator.Source(),
		})
		return
	}
	// Refuse BEFORE posting when nothing claims the source, so the operator gets
	// the Wired=False reason rather than a signal that vanishes.
	if src := a.cache.Get(kindSignalSources, source); src != nil {
		if c := src.Condition("Wired"); c != nil && c.Status != "True" {
			writeJSON(w, http.StatusConflict, map[string]string{
				fieldError: "this console's signal source is not claimed by any Ready Pipeline, so nothing would answer",
				"reason":   c.Reason, "message": c.Message,
				"fix": "add " + source + " to a Ready Pipeline's signalSourceRefs",
			})
			return
		}
	}

	// Nothing is remembered here. The message this starts comes BACK as an
	// ordinary delivery carrying its own sender, and a reload reads it from the
	// conversation's record — which is what the hint map, the text matching and
	// the as-typed recovery were all standing in for.
	// A fresh task from the start form is its own aggregation unit — a new
	// conversation by construction, never a continuation of one the console
	// already displays (that case propagates the bound correlationId
	// instead; see Originator.Start).
	reason, err := a.originator.Start(r.Context(), a.adapter.PrimaryChannel(), Identity(r),
		a.adapter.ReaderKey(Identity(r)), in.Task, FreshInitiationID())
	if err != nil {
		log.Printf("origination failed: %s", sanitizeLog(err))
		writeJSON(w, http.StatusBadGateway, map[string]string{fieldError: err.Error()})
		return
	}
	if reason != "" {
		// The manager dropped it and said why. That reason is the answer, not an
		// error to translate.
		writeJSON(w, http.StatusConflict, map[string]string{fieldError: reason})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{
		"source": source,
		"note":   "the claiming Pipeline answers; the conversation appears in the list once created",
	})
}

func (a *API) handleSend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: `need {"text":"…"}`})
		return
	}
	if strings.TrimSpace(in.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: "text is required"})
		return
	}
	name := r.PathValue(pathName)
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: errNoSuchConversation})
		return
	}
	// Joined is checked FIRST: an observed conversation's refusal must say how
	// to join it, not report a correlation gap that is beside the point for a
	// conversation this console can never reply to anyway.
	if _, _, ok := a.adapter.ThreadFor(name); !ok {
		writeJSON(w, http.StatusConflict, map[string]string{
			fieldError: "this conversation has no console thread — add the console channel to its pipeline's channels[] to join it",
		})
		return
	}
	correlationID := conversationView(obj).Spec.CorrelationID
	if correlationID == "" {
		writeJSON(w, http.StatusConflict, map[string]string{
			fieldError: "this conversation predates correlation ids, so a reply cannot be routed to it",
		})
		return
	}
	identity := Identity(r)
	// A reply posts through the console's SIGNAL identity now (design D-g,
	// channel-output-only) — channel-output-only retired /channel/inbound.
	msg, err := a.adapter.Send(r.Context(), a.originator, SendRequest{
		Conversation: name, CorrelationID: correlationID, ConversationID: obj.Metadata.UID,
		Sender: identity, Reader: a.adapter.ReaderKey(identity), Text: in.Text,
	})
	if err != nil {
		if errors.Is(err, errNotJoined) {
			writeJSON(w, http.StatusConflict, map[string]string{
				fieldError: "this conversation has no console thread — add the console channel to its pipeline's channels[] to join it",
			})
			return
		}
		log.Printf("reply signal: %s", sanitizeLog(err))
		writeJSON(w, http.StatusBadGateway, map[string]string{fieldError: "sending failed"})
		return
	}
	// Your own message advances YOUR OWN watermark and nobody else's. Without
	// this the conversation you just replied to comes back unread to you the
	// moment the manager stamps lastActivity — while staying correctly unread
	// for colleagues who have not seen the exchange.
	a.stampRead(r, name)
	writeJSON(w, http.StatusAccepted, msg)
}

// stampRead marks a conversation read for the acting reader, best-effort: it is
// bookkeeping about what that person has already seen, so a failure must never
// fail the action that caused it. Silent when the console resolves no reader
// (no salt, or an unidentified request) — there is no per-person mark to move,
// and advancing the channel-wide one would clear the badge for everybody.
func (a *API) stampRead(r *http.Request, name string) {
	reader := a.adapter.ReaderKey(Identity(r))
	if reader == "" {
		return
	}
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		return
	}
	s := summarize(obj, a.cache.List(kindPipelines), a.cache.List(kindCoordinators), a.adapter.PrimaryChannel(), reader, a.transcripts)
	if s.ConsoleThread == "" {
		return
	}
	if _, err := a.adapter.ReportRead(r.Context(), Identity(r), reader,
		[]ReadReport{{Conversation: name, ReadAt: s.readReportTime()}}); err != nil {
		log.Printf("stamp read %s: %v", name, err)
	}
}

// ---- bulk close ---------------------------------------------------------------

// closeRequest is POST /api/conversations/close. It carries NAMES and a flag,
// and nothing else: no filter, no query, no "everything matching". What may be
// closed is what the operator selected, so a mis-set filter can never close more
// than one screen of conversations.
//
// IncludeWorking is the opt-in that abandons in-progress runs. It is the only
// thing the caller decides — the phase itself is read server-side, because a
// phase asserted by the browser is stale by definition and would make the caller
// the author of its own authorization.
type closeRequest struct {
	Names          []string `json:"names"`
	IncludeWorking bool     `json:"includeWorking,omitempty"`
}

// Close outcomes. `skipped` is a conversation this console could not or would
// not close and said why; `failed` is one it tried to close and could not.
const (
	closeOutcomeClosed  = "closed"
	closeOutcomeSkipped = "skipped"
	closeOutcomeFailed  = "failed"

	errNoSuchConversation = "no such conversation"
)

// CloseResult is one conversation's outcome. A batch reports one of these per
// requested name — "12 of 15 closed" is the only honest summary of a batch, and
// a single verdict cannot carry the reasons.
type CloseResult struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// handleBulkClose ends a batch of conversations by calling close on each one
// through the command surface (design D-a, channel-output-only) — the same
// command, the same code path, the same archiving and teardown a person
// typing it gets.
//
// It is a FAN-OUT, deliberately, and not a manager-side batch verb: a second
// implementation of ending a conversation would be free to drift from the
// first, and the first divergence (a farewell not posted, a finalizer not
// run, a slot not released) would be found in production.
//
// The walk is sequential and never aborts: a failing name is recorded and the
// walk continues, because a batch that stops on its first bad row is a batch
// nobody can reason about.
func (a *API) handleBulkClose(w http.ResponseWriter, r *http.Request) {
	var in closeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: `need {"names":["…"]}`})
		return
	}
	if len(in.Names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: "names is required"})
		return
	}
	// The cap is the list page size, enforced HERE and not only in the selection
	// UI: the blast radius must equal one screen of conversations regardless of
	// what the client sends.
	if len(in.Names) > conversationPageSize {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			fieldError: "a close batch is limited to " + strconv.Itoa(conversationPageSize) + " conversations",
		})
		return
	}

	identity := Identity(r)
	results := make([]CloseResult, 0, len(in.Names))
	for _, name := range in.Names {
		results = append(results, a.closeOne(r, name, in.IncludeWorking, identity))
	}
	totals := map[string]int{closeOutcomeClosed: 0, closeOutcomeSkipped: 0, closeOutcomeFailed: 0}
	for _, res := range results {
		totals[res.Outcome]++
	}
	// 200 for a mixed batch: the request was executed, and a partial result is
	// the normal outcome rather than a transport failure.
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"closed":  totals[closeOutcomeClosed],
		"skipped": totals[closeOutcomeSkipped],
		"failed":  totals[closeOutcomeFailed],
	})
}

// closeOne decides and performs one conversation's close. Every decision is
// taken from cached CR state — the client supplies names and a flag, nothing
// else.
func (a *API) closeOne(r *http.Request, name string, includeWorking bool, identity string) CloseResult {
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		return CloseResult{Name: name, Outcome: closeOutcomeFailed,
			Reason: "no such conversation — it may already have been closed"}
	}
	if parent := memberParent(obj); parent != "" {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped,
			Reason: "this is a member invoked by " + parent + " — close " + parent + " instead"}
	}
	if obj.Metadata.DeletionTimestamp != "" {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped,
			Reason: "already closing"}
	}
	if !includeWorking && strings.EqualFold(conversationView(obj).Status.Phase, "Working") {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped,
			Reason: "working — closing it would abandon the run in progress"}
	}
	if _, _, ok := a.adapter.ThreadFor(name); !ok {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped, Reason: notJoinedReason}
	}
	if err := a.adapter.Close(r.Context(), name, identity); err != nil {
		if errors.Is(err, errNoCommandCredential) {
			return CloseResult{Name: name, Outcome: closeOutcomeSkipped, Reason: noCommandReason}
		}
		log.Printf("bulk close %s: %v", name, err)
		return CloseResult{Name: name, Outcome: closeOutcomeFailed, Reason: "closing failed"}
	}
	log.Printf("console write: action=bulk-close identity=%s conversation=%s", identity, name)
	return CloseResult{Name: name, Outcome: closeOutcomeClosed}
}

// handleMarkRead marks the selected conversations' console threads read.
//
// The request carries NAMES ONLY. The watermark for each is read here off the
// conversation's own cached state, so the browser cannot report having seen
// activity it never rendered — and the manager clamps and enforces
// monotonicity on top of that.
//
// Selection-scoped and bounded at one page, for the reason bulk close is: there
// is no "mark everything matching the filter", because the blast radius must
// equal one screen of conversations.
type markReadRequest struct {
	Names []string `json:"names"`
}

// decodeMarkRead validates a mark-read request. It has written the refusal
// itself when it returns false.
func (a *API) decodeMarkRead(w http.ResponseWriter, r *http.Request) (markReadRequest, bool) {
	var in markReadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: `need {"names":["…"]}`})
		return in, false
	}
	if len(in.Names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: "names is required"})
		return in, false
	}
	if len(in.Names) > conversationPageSize {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			fieldError: "a read batch is limited to " + strconv.Itoa(conversationPageSize) + " conversations",
		})
		return in, false
	}
	return in, true
}

// markContext bundles the lookups mark-read and mark-unread both need, to
// stay under revive's five-argument limit on the functions that take it.
type markContext struct {
	pipelines, coordinators []*Object
	consoleChannel, reader  string
}

// buildMarkReadReports resolves each named conversation's read report, or
// records why it could not be read.
func (a *API) buildMarkReadReports(names []string, mc markContext) ([]ReadReport, []ReadResult) {
	reports := make([]ReadReport, 0, len(names))
	results := make([]ReadResult, 0, len(names))
	for _, name := range names {
		obj := a.cache.Get(kindConversations, name)
		if obj == nil {
			results = append(results, ReadResult{Name: name, Outcome: closeOutcomeFailed,
				Reason: errNoSuchConversation})
			continue
		}
		s := summarize(obj, mc.pipelines, mc.coordinators, mc.consoleChannel, mc.reader, a.transcripts)
		reports = append(reports, ReadReport{Conversation: name, ReadAt: s.readReportTime()})
	}
	return reports, results
}

// readSubmission names the reader a report is filed as, and the one log
// line and failure reason its action uses.
type readSubmission struct {
	reader, logAction, failReason string
}

// submitReadReports hands a non-empty batch to the adapter, folding any
// failure into results per conversation under the given reason.
func (a *API) submitReadReports(r *http.Request, reports []ReadReport, results []ReadResult, sub readSubmission) []ReadResult {
	if len(reports) == 0 {
		return results
	}
	out, err := a.adapter.ReportRead(r.Context(), Identity(r), sub.reader, reports)
	if err != nil {
		reason := sub.failReason
		if errors.Is(err, errNoCommandCredential) {
			reason = noCommandReason
		}
		log.Printf("%s: %v", sub.logAction, err)
		for _, rep := range reports {
			results = append(results, ReadResult{Name: rep.Conversation,
				Outcome: closeOutcomeFailed, Reason: reason})
		}
		return results
	}
	return append(results, out...)
}

// writeReadResults totals the batch's outcomes, logs the action, and
// answers the caller. Attributed like every other action this console
// takes, and NOT behind the write gate: a watermark instructs no agent and
// starts no work.
func (a *API) writeReadResults(w http.ResponseWriter, r *http.Request, action string, names []string, results []ReadResult) {
	totals := map[string]int{}
	for _, res := range results {
		totals[res.Outcome]++
	}
	log.Printf("console read: action=%s identity=%s conversations=%d", action, Identity(r), len(names))
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"marked":  totals["marked"], "skipped": totals[closeOutcomeSkipped], "failed": totals[closeOutcomeFailed],
	})
}

func (a *API) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	in, ok := a.decodeMarkRead(w, r)
	if !ok {
		return
	}
	if !a.requireIdentity(w, r) {
		return
	}

	mc := markContext{
		pipelines:      a.cache.List(kindPipelines),
		coordinators:   a.cache.List(kindCoordinators),
		consoleChannel: a.adapter.PrimaryChannel(),
		reader:         a.adapter.ReaderKey(Identity(r)),
	}
	reports, results := a.buildMarkReadReports(in.Names, mc)
	results = a.submitReadReports(r, reports, results, readSubmission{
		reader: mc.reader, logAction: "mark read", failReason: "marking read failed",
	})
	a.writeReadResults(w, r, "mark-read", in.Names, results)
}

type markUnreadRequest struct {
	Names []string `json:"names"`
}

// decodeMarkUnread validates a mark-unread request and resolves the acting
// reader. It has written the refusal itself when it returns false.
func (a *API) decodeMarkUnread(w http.ResponseWriter, r *http.Request) (markUnreadRequest, string, bool) {
	var in markUnreadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: `need {"names":["…"]}`})
		return in, "", false
	}
	if len(in.Names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: "names is required"})
		return in, "", false
	}
	if len(in.Names) > conversationPageSize {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			fieldError: "an unread batch is limited to " + strconv.Itoa(conversationPageSize) + " conversations",
		})
		return in, "", false
	}
	reader := a.adapter.ReaderKey(Identity(r))
	if reader == "" {
		writeJSON(w, http.StatusConflict, map[string]string{
			fieldError: "this console has no reader salt projected, so there is no per-person mark to rewind",
		})
		return in, "", false
	}
	return in, reader, true
}

// buildMarkUnreadReports resolves each named conversation's rewind target
// for the acting reader, or records why it has nothing to rewind.
func (a *API) buildMarkUnreadReports(names []string, mc markContext) ([]ReadReport, []ReadResult) {
	reports := make([]ReadReport, 0, len(names))
	results := make([]ReadResult, 0, len(names))
	for _, name := range names {
		obj := a.cache.Get(kindConversations, name)
		if obj == nil {
			results = append(results, ReadResult{Name: name, Outcome: closeOutcomeFailed,
				Reason: errNoSuchConversation})
			continue
		}
		s := summarize(obj, mc.pipelines, mc.coordinators, mc.consoleChannel, mc.reader, a.transcripts)
		at, ok := s.RewindTarget()
		if !ok {
			results = append(results, ReadResult{Name: name, Outcome: closeOutcomeSkipped,
				Reason: "nothing on this console thread has to be read yet"})
			continue
		}
		reports = append(reports, ReadReport{Conversation: name, ReadAt: at, Rewind: true})
	}
	return reports, results
}

// handleMarkUnread rewinds the selection's console-thread watermark for the
// ACTING reader alone — design D-E's reader-scoped "mark unread". Bounded
// and attributed exactly as mark read is, and mirrors its shape: names only,
// the server reads each conversation's own state for the time to report.
//
// ABSENT a resolved reader (no salt projected, or an unidentified request)
// there is no per-person watermark to rewind, and rewinding the
// CHANNEL-WIDE one would un-read the thread for every other reader too — so
// the whole request is refused rather than degrading to that, which is also
// what makes the UI's own "mark unread is absent with no reader" rule a
// server-enforced fact rather than a client courtesy.
func (a *API) handleMarkUnread(w http.ResponseWriter, r *http.Request) {
	in, reader, ok := a.decodeMarkUnread(w, r)
	if !ok {
		return
	}
	if !a.requireIdentity(w, r) {
		return
	}

	mc := markContext{
		pipelines:      a.cache.List(kindPipelines),
		coordinators:   a.cache.List(kindCoordinators),
		consoleChannel: a.adapter.PrimaryChannel(),
		reader:         reader,
	}
	reports, results := a.buildMarkUnreadReports(in.Names, mc)
	results = a.submitReadReports(r, reports, results, readSubmission{
		reader: reader, logAction: "mark unread", failReason: "marking unread failed",
	})
	a.writeReadResults(w, r, "mark-unread", in.Names, results)
}

// notJoinedReason names the FIX rather than the failure: reach is bounded by
// the threads this console holds, and the binding that would extend it is the
// pipeline's channels[].
const notJoinedReason = "the console holds no thread on this conversation — " +
	"add the console channel to its pipeline's channels[] to join it"

// noCommandReason names the FIX for the one command-layer precondition this
// console cannot satisfy on its own: the chart projects commandToken from the
// manager's own commandAuth Secret, and until that copy lands every command
// action is unavailable rather than erroring.
const noCommandReason = "this console holds no command credential yet — " +
	"commands are unavailable until the chart's commandAuth credential reaches it"

// Agent is one addressable pipeline offered by the composer's typeahead.
// Entry is one thing a person may type, as the composer offers it.
//
// NAMED FOR WHAT IT IS. It used to be `Agent`, which was wrong twice: an agent
// in this project is a DEFINITION inside a profile's repository, and this list
// has never held one. What a message addresses is a PIPELINE.
type Entry struct {
	// Kind is `builtin` or `pipeline`.
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Description is menu text — for a pipeline, the profile answering for it.
	Description string `json:"description,omitempty"`
	// Icon is how the entry is recognised in a list — an emoji, or nothing.
	// Drawn by the surface; the manager interprets it no further.
	Icon string `json:"icon,omitempty"`
	// Position is `general` (the composer that starts a conversation) or
	// `thread` (the one attached to an existing conversation). The two take
	// disjoint sets, and the console is a surface that can honour the
	// difference.
	Position string `json:"position"`
	// Profile is what tells two pipelines apart when their names do not.
	Profile string `json:"profile,omitempty"`
}

// handleVocabulary lists what a message can address, for the composer
// typeahead.
//
// READY ONLY, and that is not a detail: `/agents` filters the same way, so
// filtering differently here would make the surface answer one question two
// ways. An unready pipeline names wiring that does not resolve, so offering it
// would invite a request that cannot be served.
//
// Everything comes from the cache the console already list/watches — no new
// RBAC, no manager endpoint, no CRD field. The listing is ADVISORY: a stale
// entry produces an addressed message to an unknown pipeline, which the router
// already answers with "unknown agent".
//
// It is not scoped to the console's own signal source, because addressing is
// not scoped either — a command resolves by NAME, with no claim check. Scoping
// the list would hide pipelines that would in fact answer.
//
// The response also carries "icons", a (kind, name) → icon map covering
// every authored kind (entity-icons, design D-4's fourth bullet) — for a
// surface that holds only a name, such as a conversation row showing its
// originating Pipeline's icon or a signal card showing its SignalSource's,
// neither of which otherwise fetches that object.
func (a *API) handleVocabulary(w http.ResponseWriter, r *http.Request) {
	// PROJECTED FROM THE MANAGER'S OWN VOCABULARY, not walked from the Pipeline
	// cache a second time. The typeahead here and a chat transport's command
	// menu answer the same question, and two derivations of one fact drift —
	// which is the whole reason the manager publishes it.
	if a.mgr != nil {
		if v, err := a.mgr.Vocabulary(r.Context()); err == nil {
			out := make([]Entry, 0, len(v.Entries))
			for _, e := range v.Entries {
				out = append(out, Entry{
					Kind: e.Kind, Name: e.Name, Description: e.Description,
					Icon: e.Icon, Position: e.Position, Profile: e.Profile,
				})
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
			writeJSON(w, http.StatusOK, map[string]any{
				"entries": out, "revision": v.Revision, "icons": a.entityIcons(),
			})
			return
		}
	}
	// The manager is unreachable or predates the vocabulary. Fall back to the
	// Pipeline view this console already holds: a composer with no listing is
	// worse than one built from a second source, and this path offers exactly
	// what the old endpoint did.
	out := []Entry{}
	for _, p := range a.cache.List(kindPipelines) {
		if c := p.Condition("Ready"); c == nil || c.Status != "True" {
			continue
		}
		profile := decodeSpec[pipelineSpec](p.Spec).ProfileRef.Name
		out = append(out, Entry{
			Kind: "pipeline", Name: p.Metadata.Name, Position: "general",
			Description: profile, Profile: profile, Icon: iconOf(p),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{"entries": out, "icons": a.entityIcons()})
}

// plural renders "1 source" / "2 sources".
func plural(n int, word string) string {
	s := word
	if n != 1 {
		s += "s"
	}
	return strconv.Itoa(n) + " " + s
}

// ---- delete and reopen --------------------------------------------------------
//
// Both exist because closing stopped deleting. A CLOSED conversation is inert
// but intact: it holds no thread, so neither verb can be a command posted on
// one, and both are manager verbs the console CALLS. The console still performs
// no Kubernetes write.

const deleteOutcomeDeleted = "deleted"

// handleBulkDelete reclaims a batch of CLOSED conversations.
//
// Mirrors bulk close in every mechanical respect — the same page-size bound
// enforced server-side, the same explicit names, the same per-item outcomes and
// totals, the same never-abort walk. What it does NOT mirror is implicitness: a
// name that is not already Closed is SKIPPED with "close it first", never
// closed on the way through. A close-then-delete batch would do the
// irreversible thing to conversations that were still working, behind a
// confirmation that named only the delete.
func (a *API) handleBulkDelete(w http.ResponseWriter, r *http.Request) {
	var in closeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: `need {"names":["…"]}`})
		return
	}
	if len(in.Names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{fieldError: "names is required"})
		return
	}
	if len(in.Names) > conversationPageSize {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			fieldError: "a delete batch is limited to " + strconv.Itoa(conversationPageSize) + " conversations",
		})
		return
	}

	identity := Identity(r)
	results := make([]CloseResult, 0, len(in.Names))
	for _, name := range in.Names {
		results = append(results, a.deleteOne(r, name, identity))
	}
	totals := map[string]int{deleteOutcomeDeleted: 0, closeOutcomeSkipped: 0, closeOutcomeFailed: 0}
	for _, res := range results {
		totals[res.Outcome]++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"deleted": totals[deleteOutcomeDeleted],
		"skipped": totals[closeOutcomeSkipped],
		"failed":  totals[closeOutcomeFailed],
	})
}

// deleteOne decides and performs one conversation's deletion. Every decision is
// taken from cached CR state; the client supplies names and nothing else.
func (a *API) deleteOne(r *http.Request, name, identity string) CloseResult {
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		return CloseResult{Name: name, Outcome: closeOutcomeFailed,
			Reason: "no such conversation — it may already have been deleted"}
	}
	if parent := memberParent(obj); parent != "" {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped,
			Reason: "this is a member invoked by " + parent + " — delete " + parent + " instead"}
	}
	if obj.Metadata.DeletionTimestamp != "" {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped, Reason: "already deleting"}
	}
	if phase := conversationView(obj).Status.Phase; !strings.EqualFold(phase, "Closed") {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped,
			Reason: "close it first — deleting removes its recorded answers, which is not something to do to a live conversation"}
	}
	// PrimaryChannel rather than ThreadFor: a closed conversation's thread is
	// archived and may be gone, so requiring a live thread binding would
	// refuse every conversation this verb exists for (matches the console's
	// pre-/command/* reach for delete/reopen).
	if a.adapter.PrimaryChannel() == "" {
		return CloseResult{Name: name, Outcome: closeOutcomeSkipped, Reason: notJoinedReason}
	}
	if err := a.adapter.Delete(r.Context(), name, identity); err != nil {
		if errors.Is(err, errNoCommandCredential) {
			return CloseResult{Name: name, Outcome: closeOutcomeSkipped, Reason: noCommandReason}
		}
		log.Printf("bulk delete %s: %v", name, err)
		return CloseResult{Name: name, Outcome: closeOutcomeFailed, Reason: "deleting failed"}
	}
	log.Printf("console write: action=bulk-delete identity=%s conversation=%s", identity, name)
	return CloseResult{Name: name, Outcome: deleteOutcomeDeleted}
}

// handleReopen brings ONE closed conversation back. Per-row on purpose: a bulk
// reopen would re-materialise threads across every bound channel at once.
func (a *API) handleReopen(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue(pathName)
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: errNoSuchConversation})
		return
	}
	if phase := conversationView(obj).Status.Phase; !strings.EqualFold(phase, "Closed") {
		writeJSON(w, http.StatusConflict, map[string]string{
			fieldError: "only a closed conversation can be reopened; this one is " + strings.ToLower(phase)})
		return
	}
	if a.adapter.PrimaryChannel() == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{fieldError: notJoinedReason})
		return
	}
	if err := a.adapter.Reopen(r.Context(), name, Identity(r)); err != nil {
		if errors.Is(err, errNoCommandCredential) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{fieldError: noCommandReason})
			return
		}
		// The manager refuses a reopen whose wiring is gone and NAMES the
		// missing object; pass that through rather than flattening it, because
		// "reopen failed" sends nobody anywhere.
		writeJSON(w, http.StatusConflict, map[string]string{fieldError: err.Error()})
		return
	}
	log.Printf("console write: action=reopen identity=%s conversation=%s", Identity(r), name)
	writeJSON(w, http.StatusOK, map[string]string{"outcome": "reopened", "name": name})
}

// handleResetContext drops a conversation's stored context, over the command
// credential (design D-g) — the console's one other per-conversation command
// beside close/reopen/delete. No thread/joined check: a context reset names
// no channel at all, and the command layer's reach is the credential alone.
func (a *API) handleResetContext(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue(pathName)
	obj := a.cache.Get(kindConversations, name)
	if obj == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: errNoSuchConversation})
		return
	}
	if err := a.adapter.ResetContext(r.Context(), name, Identity(r)); err != nil {
		if errors.Is(err, errNoCommandCredential) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{fieldError: noCommandReason})
			return
		}
		// The manager refuses a reset it cannot perform and NAMES why (no
		// context ever promised, already running); pass that through rather
		// than flattening it, matching reopen's own error-passthrough.
		writeJSON(w, http.StatusConflict, map[string]string{fieldError: err.Error()})
		return
	}
	log.Printf("console write: action=reset-context identity=%s conversation=%s", Identity(r), name)
	writeJSON(w, http.StatusAccepted, map[string]string{"outcome": "reset-context", "name": name})
}

// pageByTree returns the limit trees starting at offset, every row of each.
// A tree is a root and everything its members descend from it; trees are
// ordered by their most recently active row (rows arrive newest first), and a
// row whose parent is not known stands as its own tree. offset and limit count
// trees — the rows of one are never split across two pages.
func pageByTree(rows []ConversationSummary, parents map[string]string, offset, limit int) []ConversationSummary {
	rootOf := func(name string) string {
		for hop := 0; hop < 64; hop++ {
			p, ok := parents[name]
			if !ok {
				break
			}
			name = p
		}
		return name
	}
	var order []string
	trees := map[string][]ConversationSummary{}
	for _, r := range rows {
		root := rootOf(r.Name)
		if _, seen := trees[root]; !seen {
			order = append(order, root)
		}
		trees[root] = append(trees[root], r)
	}
	if offset > len(order) {
		offset = len(order)
	}
	end := offset + limit
	if end > len(order) {
		end = len(order)
	}
	page := []ConversationSummary{}
	for _, root := range order[offset:end] {
		page = append(page, trees[root]...)
	}
	return page
}

// conversationNamesByID maps each conversation's system ID (its UID here) to
// its name. A member's spec.causedBy.parent holds its parent's ID since
// conversation-identity, while every console surface keys a conversation by
// name.
func conversationNamesByID(convs []*Object) map[string]string {
	ids := make(map[string]string, len(convs))
	for _, o := range convs {
		if o.Metadata.UID != "" {
			ids[o.Metadata.UID] = o.Metadata.Name
		}
	}
	return ids
}

// nameTheParent rewrites a member's causedBy.parent from the parent's ID to
// the parent's name, which is what the console's API has always carried and
// what the browser's tree, scopes and breadcrumbs resolve against. A parent
// the cache does not hold, or one already a name, is left as it was.
func nameTheParent(s *ConversationSummary, ids map[string]string) {
	if s.CausedBy == nil {
		return
	}
	if name, ok := ids[s.CausedBy.Parent]; ok {
		p := *s.CausedBy
		p.Parent = name
		s.CausedBy = &p
	}
}
