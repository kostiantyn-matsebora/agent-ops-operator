package conversations_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

func caused(o *kernel.Object, parent, entry string) *kernel.Object {
	o.Spec = json.RawMessage(strings.TrimSuffix(string(o.Spec), "}") +
		`,"causedBy":{"parent":"` + parent + `","entry":"` + entry + `"}}`)
	return o
}

func coordinated(o *kernel.Object, coordinator string) *kernel.Object {
	o.Spec = json.RawMessage(strings.TrimSuffix(string(o.Spec), "}") + `,"coordinatorRef":{"name":"` + coordinator + `"}}`)
	return o
}

func startedBy(o *kernel.Object, channel, key string) *kernel.Object {
	o.Spec = json.RawMessage(strings.TrimSuffix(string(o.Spec), "}") +
		`,"originReader":{"channel":"` + channel + `","key":"` + key + `"}}`)
	return o
}

func names(items []contract.Summary) []string {
	out := make([]string, 0, len(items))
	for _, s := range items { //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		out = append(out, s.Name)
	}
	return out
}

func has(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// A page counts TREES: a coordinator is never listed without the members the
// list draws beneath it (a cut at N rows once separated the two).
func TestTheListPagesByRootsKeepingEveryMember(t *testing.T) {
	var objs []*kernel.Object //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for i := range 4 {
		root := fmt.Sprintf("root%d", i)
		objs = append(objs, coretest.Obj("conversations", root, "1", `{"profileRef":{"name":"ops"}}`,
			fmt.Sprintf(`{"phase":"Idle","lastActivity":"2026-08-09T10:%02d:00Z"}`, i*10)))
		for m := range 3 {
			objs = append(objs, caused(coretest.Obj("conversations", fmt.Sprintf("%s-m%d", root, m), "1",
				`{"profileRef":{"name":"ops"}}`,
				fmt.Sprintf(`{"phase":"Closed","lastActivity":"2026-08-09T10:%02d:00Z"}`, i*10+m+1)), root, "triage"))
		}
	}
	e := compose(t, objs...)

	var page contract.Page
	e.get("/api/conversations/?limit=2", &page)
	got := names(page.Items)
	if len(got) != 8 || page.Total != 16 {
		t.Fatalf("two trees are eight rows of sixteen, got %d of %d: %v", len(got), page.Total, got)
	}
	for _, root := range []string{"root3", "root2"} {
		for m := range 3 {
			if !has(got, fmt.Sprintf("%s-m%d", root, m)) {
				t.Fatalf("%s lost a member to the page: %v", root, got)
			}
		}
	}
	if has(got, "root1") {
		t.Fatalf("the page held a third tree: %v", got)
	}
	e.get("/api/conversations/?limit=2&offset=2", &page)
	if got = names(page.Items); len(got) != 8 || !has(got, "root1") || !has(got, "root0-m2") {
		t.Fatalf("second page continues by trees, not rows: %v", got)
	}
}

func TestTheListFiltersServerSideAndDropsRunHistoryFromRows(t *testing.T) {
	e := compose(t, answered("a", ""), joined("b"))
	var page contract.Page
	e.get("/api/conversations/?phase=idle", &page)
	if page.Total != 1 || page.Items[0].Name != "a" {
		t.Fatalf("phase filter: %+v", names(page.Items))
	}
	if len(page.Items[0].Runs) != 0 || page.Items[0].RunCount != 1 {
		t.Fatalf("a list row carries the count, never the runs: %+v", page.Items[0])
	}
	e.get("/api/conversations/?search=B", &page)
	if page.Total != 1 || page.Items[0].Name != "b" {
		t.Fatalf("search filter: %v", names(page.Items))
	}
	if len(page.Facets["phase"]) == 0 {
		t.Fatalf("facets are built from what exists: %+v", page.Facets)
	}
}

// The reader's key is salted, so "Mine" is answered for whoever is asking.
func TestMineFilterAndPerCoordinatorScopeCount(t *testing.T) {
	// Under the shared token the console resolves everyone to the same identity.
	e := compose(t,
		answered("started-by-me", ""), answered("started-by-nobody", ""), answered("a-coordinator-root", ""),
		coretest.Obj("coordinators", "triage", "1", "{}", "{}"))
	key := readerKeyOf(e)
	for _, name := range []string{"started-by-me"} {
		o := e.svc.Cache.Get("conversations", name)
		startedBy(o, "console", key)
	}
	coordinated(e.svc.Cache.Get("conversations", "a-coordinator-root"), "triage")

	var page contract.Page
	e.get("/api/conversations/?mine=true", &page)
	if page.Total != 1 || page.Items[0].Name != "started-by-me" || !page.Items[0].Mine {
		t.Fatalf("mine filter: %v", names(page.Items))
	}
	e.get("/api/conversations/?count=1", &page)
	if page.Scopes["mine"] != 1 || page.Scopes["triage"] != 1 {
		t.Fatalf("scope counts for mine and the Coordinator's own name: %+v", page.Scopes)
	}
	if _, ok := page.Scopes["incidents"]; ok {
		t.Fatalf("the retired 'incidents' scope must not be computed: %+v", page.Scopes)
	}
	if len(page.Items) != 0 || page.UnreadTotal != page.Scopes["open"] {
		t.Fatalf("count-only carries no rows and one unread total: %+v", page)
	}
}

// Every scope but Closed is an UNREAD count over roots; a member never counts.
func TestScopesCountUnreadRootsAndNeverMembersOrReadRows(t *testing.T) {
	member := caused(answered("member", ""), "uid-root", "triage")
	root := answered("root", "")
	root.Metadata.UID = "uid-root"
	e := compose(t, root, member, answered("read", tLate), closedUnread("gone"))
	var page contract.Page
	e.get("/api/conversations/?count=1", &page)
	if page.Scopes["open"] != 1 || page.Scopes["closed"] != 1 || page.UnreadTotal != 1 {
		t.Fatalf("open counts the unread non-closed root alone, closed the unread closed root: %+v", page)
	}
}

func closedUnread(name string) *kernel.Object {
	o := answered(name, "")
	o.Status = json.RawMessage(strings.Replace(string(o.Status), `"phase":"Idle"`, `"phase":"Closed"`, 1))
	return o
}

func readerKeyOf(e *env) string {
	return e.composedReaderKey("token")
}

func TestTheDetailMergesTheLiveBufferWithTheDurableRecordAndTheRecordWins(t *testing.T) {
	conv := answered("c1", "")
	e := compose(t, conv)
	thread := "console-uid-c1"
	// the buffer already holds the run's answer, under the manager's own op id
	if err := e.composed.Receiver.ReceiveOp(t.Context(), contract.Op{
		ID: "send:c1:console:r0", Channel: "console", Kind: contract.OpSend, ThreadID: &thread,
		Message: &contract.OpMessage{Kind: "answer", Body: "the fix"},
	}); err != nil {
		t.Fatal(err)
	}
	var d contract.Detail
	e.get("/api/conversations/c1", &d)
	answers := 0
	for _, m := range d.Transcript {
		if m.Kind == contract.MsgAgent && m.Text == "the fix" {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("an answer present in both appears once: %+v", d.Transcript)
	}
	if d.Conversation.Name != "c1" || !d.Conversation.Joined || d.YAML == "" || d.Object == nil {
		t.Fatalf("the view is the summary, the object and its YAML: %+v", d.View)
	}
}

// With NO live buffer at all, the record alone fills the thread, and a root that
// binds no console channel still reads its history.
func TestTheDetailRebuildsTheTranscriptFromTheRecordWithNoConsoleThread(t *testing.T) {
	conv := coretest.Obj("conversations", "observed", "1", `{"profileRef":{"name":"ops"}}`,
		`{"phase":"Idle","threads":[{"channel":"telegram","threadId":"9"}],`+
			`"runs":[{"runId":"r1","status":"succeeded","result":"seen on telegram","finishedAt":"`+tLate+`"}]}`)
	e := compose(t, conv)
	var d contract.Detail
	e.get("/api/conversations/observed", &d)
	if len(d.Transcript) != 1 || d.Transcript[0].Text != "seen on telegram" {
		t.Fatalf("transcript: %+v", d.Transcript)
	}
	if d.JoinHint == nil || !strings.Contains(d.JoinHint["fix"], "console") {
		t.Fatalf("a conversation the console is not on says how to join: %+v", d.JoinHint)
	}
}

func TestTheDetailAndTheGraphRefuseAnUnknownConversation(t *testing.T) {
	e := compose(t)
	for _, path := range []string{"/api/conversations/ghost", "/api/conversations/ghost/graph"} {
		if rec := e.do(http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
}

func TestTheGraphIsBuiltFromTheConversationsOwnRecordedBindings(t *testing.T) {
	conv := coretest.Obj("conversations", "c1", "1",
		`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}],"toolsets":{"refs":[{"name":"gone"}]}}`,
		`{"phase":"Idle","runtimePod":"agentops-conv-c1","threads":[{"channel":"console","threadId":"t"}]}`)
	objs := append(coretest.Install(), conv,
		coretest.Obj("pods", "agentops-conv-c1", "1", `{"nodeName":"n"}`, `{"phase":"Running"}`))
	e := compose(t, objs...)
	var g contract.Graph
	e.get("/api/conversations/c1/graph", &g)
	ids := map[string]contract.GraphNode{}
	for _, n := range g.Nodes {
		ids[n.ID] = n
	}
	for _, want := range []string{"conversations/c1", "agentprofiles/k8s-engineer", "agentruntimes/default",
		"channels/console", "channeladapters/console", "pods/agentops-conv-c1"} {
		if _, ok := ids[want]; !ok {
			t.Fatalf("%s missing from the graph: %v", want, g.Nodes)
		}
	}
	if n := ids["mcptoolsets/gone"]; n.Health != kernel.HealthBad || n.Reason != "NotFound" {
		t.Fatalf("what the run used is drawn even when it is gone: %+v", n)
	}
	dangling := false
	for _, edge := range g.Edges {
		dangling = dangling || (edge.To == "mcptoolsets/gone" && edge.Dangling)
	}
	if !dangling {
		t.Fatalf("a recorded reference to a missing object is a dangling edge: %+v", g.Edges)
	}
	// the Pipeline now binds a toolset the conversation did not run with
	if g.Pipeline != "k8s-ops" || !g.Diverged || len(g.Drift) != 1 || !strings.Contains(g.Drift[0], "toolsets") {
		t.Fatalf("the graph shows what ran and reports the wiring has moved: %+v", g)
	}
	if rec := e.do(http.MethodGet, "/api/conversations/c1/graph", ""); !strings.Contains(rec.Body.String(), `"events":[]`) {
		t.Fatalf("events is always an array: %s", rec.Body.String())
	}
}

func TestTheChannelFeedMergesEveryServedChannelsGeneralThread(t *testing.T) {
	e := compose(t)
	e.svc.Settings.AdoptChannels([]string{"console", "ops"})
	for i, ch := range []string{"console", "ops"} {
		if err := e.composed.Receiver.ReceiveOp(t.Context(), contract.Op{
			ID: fmt.Sprintf("n%d", i), Channel: ch, Kind: contract.OpSend,
			Message: &contract.OpMessage{Kind: "notice", Body: "🤖 listing " + ch},
		}); err != nil {
			t.Fatal(err)
		}
	}
	var feed contract.ChannelFeed
	e.get("/api/conversations/channel-feed", &feed)
	if feed.Channel != "console" || len(feed.Messages) != 2 {
		t.Fatalf("feed: %+v", feed)
	}
}

func TestSourcesReportWhetherTheConsoleCanOriginateAndWhatClaimsIt(t *testing.T) {
	e := compose(t, coretest.Install()...)
	e.sub.source = "orphan"
	var s contract.Sources
	e.get("/api/conversations/sources", &s)
	if !s.CanOriginate || !s.WriteEnabled || len(s.Sources) != 1 {
		t.Fatalf("sources: %+v", s)
	}
	if got := s.Sources[0]; got.Wired || got.Reason != "NoPipelineClaim" || !strings.Contains(got.Patch, "signalSourceRefs") {
		t.Fatalf("an unclaimed source names why and the patch that claims it: %+v", got)
	}
	e.sub.source = "cluster-events"
	s = contract.Sources{}
	e.get("/api/conversations/sources", &s)
	if got := s.Sources[0]; !got.Wired || got.Pipeline != "k8s-ops" || got.Profile != "k8s-engineer" || got.Patch != "" {
		t.Fatalf("a claimed source names its pipeline and profile: %+v", got)
	}
	e.sub.source = ""
	s = contract.Sources{}
	e.get("/api/conversations/sources", &s)
	if s.CanOriginate || len(s.Sources) != 0 {
		t.Fatalf("with no signal identity there is no source: %+v", s)
	}
}

func TestVocabularyIsProjectedFromTheManagersOwnAndFallsBackToReadyPipelines(t *testing.T) {
	e := compose(t, coretest.Install()...)
	var v contract.Vocabulary
	e.get("/api/conversations/vocabulary", &v)
	if v.Revision != "r1" || len(v.Entries) != 2 || v.Entries[0].Name != "agents" || v.Entries[1].Icon != "🔧" {
		t.Fatalf("the manager's entries, sorted by name: %+v", v)
	}
	if _, ok := v.Icons["pipelines/k8s-ops"]; !ok {
		t.Fatalf("icons cover every authored kind: %+v", v.Icons)
	}
	e.up.noVocab = true
	e.get("/api/conversations/vocabulary", &v)
	if len(v.Entries) != 1 || v.Entries[0].Name != "k8s-ops" || v.Entries[0].Profile != "k8s-engineer" {
		t.Fatalf("only a Ready pipeline is offered when the manager cannot answer: %+v", v.Entries)
	}
}

func TestCountsAreWhatTheTopologyReadsItsBadgesFrom(t *testing.T) {
	busy := coretest.Obj("conversations", "busy", "1", `{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}]}`,
		`{"phase":"Working","inflight":{"runId":"r"}}`)
	idle := coretest.Obj("conversations", "idle", "1", `{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}]}`,
		`{"phase":"Idle"}`)
	e := compose(t, append(coretest.Install(), busy, idle)...)
	act := e.composed.Counts.RouteActivity()["pipelines/k8s-ops"]
	if act.Active != 1 || act.Recent != 2 {
		t.Fatalf("a route counts what it opened, and what is in flight: %+v", act)
	}
	if got := e.composed.Counts.UnjoinedPipelines("console"); len(got) != 1 || got[0] != "broken" {
		t.Fatalf("unjoined = %v", got)
	}
	if got := e.composed.Counts.UnjoinedPipelines(""); len(got) != 0 {
		t.Fatalf("with no console channel there is nothing to join: %v", got)
	}
}

func TestTheChannelFeedIsEmptyRatherThanNullWithNoServedChannel(t *testing.T) {
	e := compose(t)
	e.svc.Settings.AdoptChannels(nil)
	rec := e.do(http.MethodGet, "/api/conversations/channel-feed", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"messages":[]`) || !strings.Contains(rec.Body.String(), `"channel":""`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestTheListDistinguishesJoinedFromObservedAndFiltersUnread(t *testing.T) {
	observed := coretest.Obj("conversations", "observed", "1", `{"profileRef":{"name":"ops"}}`,
		`{"phase":"Idle","threads":[{"channel":"telegram","threadId":"5"}],"lastActivity":"`+tLate+`",`+
			`"runs":[{"runId":"r","status":"succeeded","result":"x","finishedAt":"`+tLate+`"}]}`)
	e := compose(t, answered("unread", ""), answered("read", tLate), observed)
	var page contract.Page
	e.get("/api/conversations/", &page)
	byName := map[string]contract.Summary{}
	for _, s := range page.Items {
		byName[s.Name] = s
	}
	if !byName["unread"].Joined || byName["observed"].Joined || byName["observed"].ConsoleThread != "" {
		t.Fatalf("joined means the console holds a thread: %+v", byName)
	}
	if !byName["unread"].Unread || byName["unread"].UnreadCount != 1 || byName["read"].Unread || byName["observed"].Unread {
		t.Fatalf("unread is a property of the console's own thread past the watermark: %+v", byName)
	}
	if lm := byName["unread"].LastMessage; lm == nil || lm.Kind != contract.MsgAgent || lm.Text != "the fix" {
		t.Fatalf("the row's snippet is the newest counted message: %+v", lm)
	}
	e.get("/api/conversations/?unread=true", &page)
	if page.Total != 1 || page.Items[0].Name != "unread" {
		t.Fatalf("the unread filter is server-side: %v", names(page.Items))
	}
	// the count is taken BEFORE the filter, so narrowing never hides a backlog
	if page.UnreadTotal != 1 {
		t.Fatalf("unreadTotal = %d", page.UnreadTotal)
	}
}

func TestTheDetailReportsTheRuntimePodAndAnArchivedThread(t *testing.T) {
	conv := coretest.Obj("conversations", "c1", "1", `{"profileRef":{"name":"ops"}}`,
		`{"phase":"Closed","runtimePod":"agentops-conv-c1","threads":[{"channel":"console","threadId":"t"}]}`)
	pod := coretest.Obj("pods", "agentops-conv-c1", "1", `{"nodeName":"node-7"}`,
		`{"phase":"Pending","containerStatuses":[{"name":"a","ready":false,"state":{"waiting":{"reason":"ImagePullBackOff"}}}]}`)
	e := compose(t, conv, pod)
	var d contract.Detail
	e.get("/api/conversations/c1", &d)
	if !d.Archived {
		t.Fatal("a Closed conversation is archived, read from the CR rather than a console session's flag")
	}
	if d.RuntimePodStatus == nil || d.RuntimePodStatus.Node != "node-7" || d.RuntimePodStatus.Problem == "" {
		t.Fatalf("the pod's own words: %+v", d.RuntimePodStatus)
	}
}

// THE SESSION ANSWERS WHAT THE SHELL OFFERS: canOriginate follows the signal
// submitter, and canCommand needs the command credential AND an identity.
func TestSessionCarriesCanOriginateAndCanCommand(t *testing.T) {
	e := compose(t)
	var authed map[string]any
	e.get("/api/session", &authed)
	if authed["canOriginate"] != true || authed["canCommand"] != true {
		t.Fatalf("an identified browser with a credential and a source: %v", authed)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/session", nil)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["canCommand"] != false || body["canOriginate"] != true {
		t.Fatalf("no identity means no command, origination is the install's: %v", body)
	}

	e.sub.source = ""
	e.get("/api/session", &authed)
	if authed["canOriginate"] != false {
		t.Fatalf("no source to originate from: %v", authed)
	}
}
