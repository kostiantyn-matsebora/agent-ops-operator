package dispatch

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

func inlineResolver(item state.InputItem) (string, error) { return item.Payload, nil }

func conv(inputs ...state.InputItem) *state.ConversationRecord {
	c := &state.ConversationRecord{}
	c.Name = "c1"
	c.Inputs = inputs
	return c
}

func profile() *agentopsv1alpha1.AgentProfile {
	p := &agentopsv1alpha1.AgentProfile{}
	p.Spec.Agent = "ha-engineer"
	p.Spec.MaxTurns = 60
	return p
}

var now = time.Date(2026, 8, 4, 0, 0, 0, 0, time.UTC)

// dispatchNext runs a work unit for the fixture's own already-claimed head
// input, with a fixed allowlist, through NextForItem — the live production
// path (GET /work claims one item off the "in.conversation" queue and
// resolves it, design conversation-inputs-on-convoy-queues D7: one input,
// one run). Capability resolution is the caller's job now (it holds the
// client that reads the bound toolsets), so these tests pin prompt/lane
// behavior only.
//
// conv()'s fixtures below still build on c.Inputs/c.Inputs[0] as a plain
// slice literal — a test-only convenience for naming the one input a case
// exercises, not a read of the deprecated record field: nothing here goes
// through dispatch.PendingInputs or the old batching path.
func dispatchNext(c *state.ConversationRecord, p *agentopsv1alpha1.AgentProfile) (WorkUnit, []string, bool, error) {
	if len(c.Inputs) == 0 { //nolint:staticcheck // test-only fixture convenience, see the doc comment above
		return WorkUnit{}, nil, false, nil
	}
	item := c.Inputs[0] //nolint:staticcheck // same
	ic := ItemContext{
		Conv: c, Profile: p,
		Tools:     Tooling{AllowedTools: "Read,Bash", Mode: agentopsv1alpha1.ToolsModeMerge},
		ContextID: c.ContextID(),
	}
	// Passing c.ContextID() is what the manager does, so tests that set the
	// RETIRED field also prove the dual-read fallback keeps working.
	u, err := NextForItem(ic, inlineResolver, now, item)
	if err != nil {
		return WorkUnit{}, nil, false, err
	}
	return u, []string{item.ID}, true, nil
}

func TestTaskUsesBuiltinTemplate(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check vacuum"})
	u, ids, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if len(ids) != 1 || ids[0] != "i1" {
		t.Fatalf("ids: %v", ids)
	}
	if u.PromptFile != "" || !strings.Contains(u.PromptText, "check vacuum") || !strings.Contains(u.PromptText, "ha-engineer") {
		t.Fatalf("built-in template not rendered: %+v", u)
	}
	if u.ResumeSessionID != "" {
		t.Fatal("task must be a fresh session")
	}
}

// TestWorkUnitConvoIsTheConversationID pins conversation-identity Decision
// 1/7: /work/done resolves a report's convo strictly by ID
// (httpapi.conversationByID), so a runtime that echoes GET /work's own convo
// field back on its completion report — the documented, contract-legal
// pattern, and what the stub runtime and runtimes/ollama's context store both
// do — must receive the ID there, never the display Name. A regression here
// 404s every completion report system-test-wide ("conversationByID: not
// found"), since Name and ID differ for every real conversation.
func TestWorkUnitConvoIsTheConversationID(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	c.ID = "id-123"
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.Convo != c.ID {
		t.Fatalf("WorkUnit.Convo = %q, want the conversation's ID %q (got Name %q)", u.Convo, c.ID, c.Name)
	}
}

// TestQueuedAgentOverrideStillDispatches pins the DEPRECATED dual-read.
// Nothing writes InputItem.Agent any more, but an input queued before the
// upgrade must still reach the agent it was parsed with — changing agent
// mid-conversation because the manager restarted would be worse than the
// retired field. Delete this test when the field goes.
func TestQueuedAgentOverrideStillDispatches(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x", Agent: "node-doctor"})
	u, _, _, _ := dispatchNext(c, profile())
	if !strings.Contains(u.PromptText, "node-doctor") {
		t.Fatalf("queued agent override ignored:\n%s", u.PromptText)
	}
}

// TestNewInputUsesProfileAgent is the post-change shape: an input carrying no
// agent — which is every input created from now on — runs the agent the
// PROFILE declares. That is the whole point of removing the override: the
// agent comes from the wiring, never from whoever typed the message.
func TestNewInputUsesProfileAgent(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if want := profile().Spec.Agent; u.Agent != want {
		t.Fatalf("agent: want profile's %q, got %q", want, u.Agent)
	}
}

func TestProfilePromptWins(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "scripts/custom.md"
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	u, _, _, _ := dispatchNext(c, p)
	// Resolved to its absolute path under /workspace (multi-repo-workspace
	// design D7) — a conversation with no snapshotted repositories still
	// resolves against the workspace root, exactly as a single repository
	// would.
	if u.PromptFile != "/workspace/scripts/custom.md" || u.PromptText != "" {
		t.Fatalf("profile prompt must win: %+v", u)
	}
	if u.PromptVars["USER_TASK"] != "x" {
		t.Fatalf("vars: %v", u.PromptVars)
	}
}

// A reply resumes the conversation's existing context, batching dropped
// (design conversation-inputs-on-convoy-queues D7: a convoy queue hands
// over one message at a time, so there is no second claim left to batch a
// run's consecutive same-type followers against — the share of runs that
// carried more than one input was never measured and D7 stands unmeasured
// on Option A, "one input, one run").
func TestReplyResumesTheConversationsContext(t *testing.T) {
	c := conv(state.InputItem{ID: "r1", Type: state.InputReply, Payload: "first"})
	c.SessionID = "sess-1"
	u, ids, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if len(ids) != 1 || ids[0] != "r1" {
		t.Fatalf("want the one claimed input's id: %v", ids)
	}
	if u.ResumeSessionID != "sess-1" || !strings.HasSuffix(u.RunID, "-resume") {
		t.Fatalf("resume expected: %+v", u)
	}
	if !strings.Contains(u.PromptText, "first") {
		t.Fatalf("reply text missing:\n%s", u.PromptText)
	}
}

func TestReplyWithoutSessionDegradesToTask(t *testing.T) {
	c := conv(state.InputItem{ID: "r1", Type: state.InputReply, Payload: "hello"})
	u, _, ok, _ := dispatchNext(c, profile())
	if !ok || u.ResumeSessionID != "" || !strings.Contains(u.PromptText, "hello") {
		t.Fatalf("degrade to task: %+v", u)
	}
}

// Exclusivity is no longer a dispatch-level check: a convoy queue hands over
// at most one message per key (commandbus's own one-in-flight-per-key rule,
// proven by internal/commandbus/nats/conformance's
// testKeyClaimOneInFlightPerKey), so GET /work never holds a second,
// already-claimed input to pass NextForItem while a run is inflight. The
// record's own Inflight only carries the current run's task uid and lease
// token now (design D4) — nothing in this package reads it any more.
//
// A conversation's "processed" filtering is retired with the batching path:
// NextForItem's caller already holds the one claimed item the bus handed
// over, so there is no list to skip the done ones out of.

func TestDefaultDeliveryIsPrintedAnswer(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	u, _, ok, _ := dispatchNext(c, profile())
	if !ok || !strings.Contains(u.PromptText, "printed answer IS the deliverable") {
		t.Fatalf("default delivery section missing:\n%s", u.PromptText)
	}
	if strings.Contains(u.PromptText, "Telegram") || strings.Contains(u.PromptText, "{{DELIVERY_INSTRUCTIONS}}") {
		t.Fatalf("channel-specific or unrendered delivery text leaked:\n%s", u.PromptText)
	}
}

// Delivery is the operator's job: no channel-supplied text can ever reach a
// prompt, so an agent never learns a transport or handles credentials.
func TestDeliveryWordingIsInvariant(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "scripts/custom.md"
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	u, _, _, _ := dispatchNext(c, p)
	if !strings.Contains(u.PromptVars["DELIVERY_INSTRUCTIONS"], "printed answer IS the deliverable") {
		t.Fatalf("delivery var missing for repo prompts: %v", u.PromptVars)
	}
	if !strings.Contains(u.PromptVars["DELIVERY_INSTRUCTIONS"], "Do not attempt to send chat messages yourself") {
		t.Fatalf("prompt must forbid agent-side posting: %v", u.PromptVars)
	}
}

func TestAlertUsesInvestigateTemplate(t *testing.T) {
	c := conv(state.InputItem{ID: "a1", Type: state.InputAlert, Payload: `{"alerts":[]}`})
	u, _, ok, _ := dispatchNext(c, profile())
	if !ok || !strings.Contains(u.PromptText, "READ-ONLY triage") || !strings.Contains(u.PromptText, `{"alerts":[]}`) {
		t.Fatalf("investigate template: %+v", u)
	}
}

// ---- toolsets mode ----------------------------------------------------------

func TestToolsModeDefaultsToMergeWhenUnset(t *testing.T) {
	if got := ToolsModeOf(nil); got != agentopsv1alpha1.ToolsModeMerge {
		t.Fatalf("nil binding: want merge, got %q", got)
	}
	if got := ToolsModeOf(&agentopsv1alpha1.ToolsetBinding{}); got != agentopsv1alpha1.ToolsModeMerge {
		t.Fatalf("empty mode: want merge, got %q", got)
	}
}

func TestToolsModeIsCarriedThrough(t *testing.T) {
	b := &agentopsv1alpha1.ToolsetBinding{Mode: agentopsv1alpha1.ToolsModeOverwrite}
	if got := ToolsModeOf(b); got != agentopsv1alpha1.ToolsModeOverwrite {
		t.Fatalf("want overwrite, got %q", got)
	}
}

// The runtime composes the wiring's tools with the agent definition's, so the
// unit must carry BOTH the mode and the agent whose definition it applies to.
func TestWorkUnitCarriesToolsModeAndAgent(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	ic := ItemContext{
		Conv: c, Profile: profile(),
		Tools:     Tooling{AllowedTools: "Bash", Mode: agentopsv1alpha1.ToolsModeOverwrite},
		ContextID: c.ContextID(),
	}
	u, err := NextForItem(ic, inlineResolver, now, c.Inputs[0]) //nolint:staticcheck // test-only fixture convenience, see dispatchNext's doc comment
	if err != nil {
		t.Fatal(err)
	}
	if u.ToolsMode != agentopsv1alpha1.ToolsModeOverwrite {
		t.Fatalf("toolsMode: want overwrite, got %q", u.ToolsMode)
	}
	if u.AllowedTools != "Bash" {
		t.Fatalf("allowedTools: want Bash, got %q", u.AllowedTools)
	}
	if u.Agent != "ha-engineer" {
		t.Fatalf("agent: want ha-engineer (the profile's), got %q", u.Agent)
	}
}

// A per-input agent override must reach the runtime too, or it would read the
// wrong definition's tools while being told to act as a different agent.
// Also pins the deprecated dual-read — see TestQueuedAgentOverrideStillDispatches.
func TestWorkUnitAgentFollowsQueuedOverride(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x", Agent: "k8s-engineer"})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.Agent != "k8s-engineer" {
		t.Fatalf("agent: want k8s-engineer, got %q", u.Agent)
	}
}

// THE DECLARATION GATES THE PROMPT, NEVER THE PARSE.
//
// Decoupling them is what makes the flag harmless, and it is the property most
// likely to be "tidied" later into a single switch — which would allow a state
// where the model emits tags nothing is looking for. That is the
// literal-tags-in-chat failure, offered as a configuration option. The other
// half is pinned in internal/chat: the parse runs whatever a profile declared.
func TestOutputFormatGatesThePromptOnly(t *testing.T) {
	build := func(p *agentopsv1alpha1.AgentProfile) WorkUnit {
		c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check the disk"})
		u, _, ok, err := dispatchNext(c, p)
		if err != nil || !ok {
			t.Fatalf("dispatch: ok=%v err=%v", ok, err)
		}
		return u
	}
	const marker = "MESSAGE FORMAT"

	// `none` is a DECLARATION, not a default — the field is required, so a
	// profile reaching dispatch has stated its contract either way.
	none := profile()
	none.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	off := build(none)
	if strings.Contains(off.SystemPrompt, marker) || strings.Contains(off.PromptText, marker) {
		t.Fatal("a profile declaring `none` must have NOTHING injected — it owns its own formatting")
	}

	p := profile()
	p.Spec.OutputFormat = agentopsv1alpha1.OutputFormatBlocks
	if on := build(p); !strings.Contains(on.SystemPrompt, marker) {
		t.Fatalf("a profile that asked for the shared format did not get it: %q", on.SystemPrompt)
	}

	// BOTH LANES, because only one of them is a string the manager holds. A
	// profile with its own prompt FILE used to be silently exempt, which made
	// "is this agent told how to format" a property of whether `prompt` was set.
	pf := profile()
	pf.Spec.OutputFormat, pf.Spec.Prompt = agentopsv1alpha1.OutputFormatBlocks, "prompts/task.md"
	file := build(pf)
	if file.PromptFile == "" {
		t.Fatal("a profile prompt must still dispatch as a file")
	}
	if !strings.Contains(file.SystemPrompt, marker) {
		t.Fatal("a profile with its own prompt file asked for the shared format and must get it")
	}

	// The profile's own role text is kept, never replaced.
	pb := profile()
	pb.Spec.OutputFormat, pb.Spec.SystemPrompt = agentopsv1alpha1.OutputFormatBlocks, "You are terse."
	if both := build(pb); !strings.Contains(both.SystemPrompt, "You are terse.") {
		t.Fatal("the profile's own role text was replaced rather than appended to")
	}
}

// ---- coordinator root framing (design D-E) ----------------------------------

// rootConv is a Coordinator's own conversation: coordinatorRef set, no
// causedBy. It is the one shape framed as coordination.
func rootConv(inputs ...state.InputItem) *state.ConversationRecord {
	c := conv(inputs...)
	c.CoordinatorRef = "triage"
	return c
}

// forbiddenInRootPrompt is what the spec says a root's framing must NOT carry:
// a checkout to read, a role file to adopt, a fallback role to act in.
var forbiddenInRootPrompt = []string{".claude/agents", "checkout", "working directory", "within your tools", "act as", "repository"}

func assertCoordinationFraming(t *testing.T, u WorkUnit, input, from string) {
	t.Helper()
	if u.PromptFile != "" {
		t.Fatalf("a root without a profile prompt renders the built-in template, got file %q", u.PromptFile)
	}
	if !strings.HasPrefix(u.PromptText, "# Coordination turn") {
		t.Fatalf("coordinate.md not rendered:\n%s", u.PromptText)
	}
	if !strings.Contains(u.PromptText, input) {
		t.Fatalf("input %q missing from prompt:\n%s", input, u.PromptText)
	}
	if !strings.Contains(u.PromptText, "It came from "+from+".") {
		t.Fatalf("FROM %q missing from prompt:\n%s", from, u.PromptText)
	}
	if !strings.Contains(u.PromptText, "printed answer IS the deliverable") {
		t.Fatalf("delivery section missing from prompt:\n%s", u.PromptText)
	}
	if strings.Contains(u.PromptText, "{{") {
		t.Fatalf("unrendered variable left in prompt:\n%s", u.PromptText)
	}
	for _, bad := range forbiddenInRootPrompt {
		if strings.Contains(strings.ToLower(u.PromptText), bad) {
			t.Fatalf("root framing must not mention %q:\n%s", bad, u.PromptText)
		}
	}
}

func TestRootSignalInputIsFramedAsCoordination(t *testing.T) {
	c := rootConv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "disk is filling on node-a",
		Origin: &state.InputOrigin{Kind: state.OriginSignal, Name: "cron-nightly", SignalKind: "task"}})
	u, ids, ok, err := dispatchNext(c, profile())
	if err != nil || !ok || len(ids) != 1 {
		t.Fatal(err, ok, ids)
	}
	assertCoordinationFraming(t, u, "> disk is filling on node-a", "a signal on source cron-nightly")
	if u.ResumeSessionID != "" || u.RuntimeContextID != "" {
		t.Fatal("a fresh root turn carries no context handle")
	}
}

func TestRootChannelInputIsFramedAsCoordination(t *testing.T) {
	c := rootConv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "look into the backlog",
		Origin: &state.InputOrigin{Kind: state.OriginChannel, Name: "ops-room", Sender: "operator-on-duty"}})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	assertCoordinationFraming(t, u, "> look into the backlog", "a person on channel ops-room (operator-on-duty)")
}

func TestRootMemberResultIsFramedAsCoordination(t *testing.T) {
	c := rootConv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "pod restarted, root cause OOM",
		Origin: &state.InputOrigin{Kind: state.OriginMember, Name: "c1-k8s-7f", Entry: "k8s"}})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	assertCoordinationFraming(t, u, "> pod restarted, root cause OOM", "the member invoked as k8s (conversation c1-k8s-7f)")
}

func TestRootManagerInputIsFramedAsCoordination(t *testing.T) {
	c := rootConv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "your last turn made no move",
		Origin: &state.InputOrigin{Kind: state.OriginManager, Name: "move-per-turn"}})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	assertCoordinationFraming(t, u, "> your last turn made no move", "the manager, under its rule move-per-turn")
}

// An input recorded before origins existed still dispatches, and says so
// rather than inventing a door it came through.
func TestRootInputWithoutOriginSaysSo(t *testing.T) {
	c := rootConv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	assertCoordinationFraming(t, u, "> x", "an input with no recorded origin")
}

// A member is a domain agent and may have a repository: `causedBy` alone keeps
// the lane templates exactly as today.
func TestMemberWithCausedByKeepsTaskTemplate(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check vacuum",
		Origin: &state.InputOrigin{Kind: state.OriginMember, Name: "root-1", Entry: "ha"}})
	c.CausedBy = &state.Provenance{Parent: "root-1", Entry: "ha"}
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if !strings.HasPrefix(u.PromptText, "# Direct task") || !strings.Contains(u.PromptText, ".claude/agents/ha-engineer.md") {
		t.Fatalf("a member must keep task.md:\n%s", u.PromptText)
	}
	if strings.Contains(u.PromptText, "Coordination turn") {
		t.Fatalf("a member must not be framed as coordination:\n%s", u.PromptText)
	}
}

// Every input type, not only tasks: an alert on a root renders the coordination
// framing with the payload fenced, never the read-only triage lane.
func TestRootAlertRendersCoordinateNotInvestigate(t *testing.T) {
	c := rootConv(state.InputItem{ID: "a1", Type: state.InputAlert, Payload: `{"alerts":[{"name":"HighLoad"}]}`,
		Origin: &state.InputOrigin{Kind: state.OriginSignal, Name: "alertmanager", SignalKind: "alert"}})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	assertCoordinationFraming(t, u, "```json\n{\"alerts\":[{\"name\":\"HighLoad\"}]}\n```", "a signal on source alertmanager")
	if strings.Contains(u.PromptText, "READ-ONLY triage") {
		t.Fatalf("investigate.md leaked into a root's alert:\n%s", u.PromptText)
	}
}

// An adopter's own prompt file is their framing: it still wins on a root, with
// the same variables plus FROM so the file can name the origin too.
func TestRootProfilePromptStillWins(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "prompts/coordinate.md"
	c := rootConv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x",
		Origin: &state.InputOrigin{Kind: state.OriginSignal, Name: "cron-nightly"}})
	u, _, ok, err := dispatchNext(c, p)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.PromptFile != "/workspace/prompts/coordinate.md" || u.PromptText != "" {
		t.Fatalf("profile prompt must win on a root: %+v", u)
	}
	if u.PromptVars["USER_TASK"] != "x" || u.PromptVars["FROM"] != "a signal on source cron-nightly" {
		t.Fatalf("vars: %v", u.PromptVars)
	}
	if !strings.Contains(u.PromptVars["DELIVERY_INSTRUCTIONS"], "printed answer IS the deliverable") {
		t.Fatalf("delivery var missing: %v", u.PromptVars)
	}
}

// A root's resumed reply still names the one origin it came from and never
// renders reply.md — batching across inputs is retired (D7, see
// TestReplyResumesTheConversationsContext), so a root resume now has
// exactly one input and one FROM phrase, never a joined "; then" chain.
func TestRootResumedReplyNamesItsOrigin(t *testing.T) {
	c := rootConv(
		state.InputItem{ID: "r1", Type: state.InputReply, Payload: "member says: OOM",
			Origin: &state.InputOrigin{Kind: state.OriginMember, Name: "c1-k8s-7f", Entry: "k8s"}},
	)
	c.SessionID = "sess-1"
	u, ids, ok, err := dispatchNext(c, profile())
	if err != nil || !ok || len(ids) != 1 {
		t.Fatal(err, ok, ids)
	}
	if u.RuntimeContextID != "sess-1" || !strings.HasSuffix(u.RunID, "-resume") {
		t.Fatalf("resume expected: %+v", u)
	}
	assertCoordinationFraming(t, u, "> member says: OOM", "the member invoked as k8s (conversation c1-k8s-7f)")
	if strings.Contains(u.PromptText, "Approval") {
		t.Fatalf("reply.md leaked into a root's resume:\n%s", u.PromptText)
	}
}

// A root's reply before any context handle exists degrades to a fresh turn,
// still framed as coordination.
func TestRootReplyWithoutContextStillFramedAsCoordination(t *testing.T) {
	c := rootConv(state.InputItem{ID: "r1", Type: state.InputReply, Payload: "hello",
		Origin: &state.InputOrigin{Kind: state.OriginChannel, Name: "ops-room"}})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.RuntimeContextID != "" {
		t.Fatal("no handle to continue")
	}
	assertCoordinationFraming(t, u, "> hello", "a person on channel ops-room")
}

// originPhrase is the one place the FROM wording lives; pin every door, the
// sender-less channel, and the two non-answers (no origin, unknown kind).
func TestOriginPhrasePerKind(t *testing.T) {
	cases := []struct {
		name string
		in   *state.InputOrigin
		want string
	}{
		{"nil", nil, "an input with no recorded origin"},
		{"signal", &state.InputOrigin{Kind: state.OriginSignal, Name: "cron"}, "a signal on source cron"},
		{"channel", &state.InputOrigin{Kind: state.OriginChannel, Name: "tg"}, "a person on channel tg"},
		{"channel+sender", &state.InputOrigin{Kind: state.OriginChannel, Name: "tg", Sender: "alice"}, "a person on channel tg (alice)"},
		{"member", &state.InputOrigin{Kind: state.OriginMember, Name: "c-9", Entry: "k8s"}, "the member invoked as k8s (conversation c-9)"},
		{"manager", &state.InputOrigin{Kind: state.OriginManager, Name: "move-per-turn"}, "the manager, under its rule move-per-turn"},
		{"unknown", &state.InputOrigin{Kind: "portal"}, `an input of unrecognized origin kind "portal"`},
	}
	for _, tc := range cases {
		if got := originPhrase(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A payload that quotes another placeholder stays literal text. The template
// is scanned once, so a value is never rescanned whatever order the map is
// walked in.
func TestRenderNeverRescansAValue(t *testing.T) {
	for range 50 {
		out := render("a={{A}} b={{B}}", map[string]string{"A": "{{B}}", "B": "tail"})
		if out != "a={{B}} b=tail" {
			t.Fatalf("a value was rescanned: %q", out)
		}
	}
}

func TestWorkUnitCarriesTheConversationsTurnLimitAsAHardCeiling(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check"})
	c.TurnLimit = 15
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.TurnLimit != 15 {
		t.Fatalf("the unit must carry the manager's ceiling as turnLimit, got %d", u.TurnLimit)
	}
	if u.MaxTurns != 15 {
		t.Fatalf("maxTurns must drop to the lower of the profile's 60 and the limit 15, got %d", u.MaxTurns)
	}
}

func TestWorkUnitKeepsTheProfilesLowerMaxTurns(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check"})
	c.TurnLimit = 100
	u, _, _, _ := dispatchNext(c, profile())
	if u.MaxTurns != 60 || u.TurnLimit != 100 {
		t.Fatalf("a profile maxTurns below the limit stays, got maxTurns=%d turnLimit=%d", u.MaxTurns, u.TurnLimit)
	}
}

func TestWorkUnitHasNoTurnLimitWhenTheManagerImposesNone(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check"})
	u, _, _, _ := dispatchNext(c, profile())
	if u.TurnLimit != 0 || u.MaxTurns != 60 {
		t.Fatalf("no limit set: want turnLimit 0 and the profile's maxTurns, got %+v", u)
	}
	p := profile()
	p.Spec.MaxTurns = 0
	c.TurnLimit = 9
	u, _, _, _ = dispatchNext(c, p)
	if u.MaxTurns != 9 {
		t.Fatalf("a profile with no maxTurns takes the limit, got %d", u.MaxTurns)
	}
}

// TestWorkUnitSendsRepoContextOnlyForOmit pins design D6
// (member-shared-workspace): the field rides the work unit only for "omit" —
// both an absent record field and an explicit "load" must reach the runtime
// as an absent repoContext, the way an unset ToolsMode reads merge.
func TestWorkUnitSendsRepoContextOnlyForOmit(t *testing.T) {
	cases := []struct {
		name   string
		record string
		want   string
	}{
		{"absent", "", ""},
		{"load", agentopsv1alpha1.RepoContextLoad, ""},
		{"omit", agentopsv1alpha1.RepoContextOmit, agentopsv1alpha1.RepoContextOmit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRepoContextOnUnit(t, tc.record, tc.want) })
	}
}

func checkRepoContextOnUnit(t *testing.T, record, want string) {
	t.Helper()
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check"})
	c.RepoContext = record
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.RepoContext != want {
		t.Fatalf("record RepoContext %q: got unit RepoContext %q, want %q", record, u.RepoContext, want)
	}
	if want != "" {
		return
	}
	if b, err := json.Marshal(u); err != nil || strings.Contains(string(b), "repoContext") {
		t.Fatalf("repoContext must be omitted from the wire shape, got %s (err=%v)", b, err)
	}
}

// A conversation's runtime sees its own context on EVERY unit once one exists,
// whatever the input's type — a member's result arrives as a task, a signal as
// an alert or a job. Without the handle the unit ran in a fresh context and
// its report (latest-wins) replaced the conversation's real handle.
func TestEveryInputTypeCarriesTheConversationsContextHandle(t *testing.T) {
	for _, typ := range []string{state.InputTask, state.InputJob, state.InputAlert, state.InputReply, state.InputRecurrence} {
		c := conv(state.InputItem{ID: "i1", Type: typ, Payload: "x"})
		c.SetContextID("ctx-1")
		u, _, ok, err := dispatchNext(c, profile())
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", typ, err, ok)
		}
		if u.RuntimeContextID != "ctx-1" || u.ResumeSessionID != "ctx-1" {
			t.Fatalf("%s unit dropped the context handle: %+v", typ, u)
		}
	}
}

// Nothing to continue yet: the first unit starts fresh, whatever its type.
func TestAConversationWithNoContextYetStartsFresh(t *testing.T) {
	for _, typ := range []string{state.InputTask, state.InputJob, state.InputAlert, state.InputReply} {
		c := conv(state.InputItem{ID: "i1", Type: typ, Payload: "x"})
		u, _, ok, err := dispatchNext(c, profile())
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", typ, err, ok)
		}
		if u.RuntimeContextID != "" || u.ResumeSessionID != "" {
			t.Fatalf("%s: a conversation with no context yet must start fresh: %+v", typ, u)
		}
	}
}

// TestNextForItemRefusesAnUnknownInputType covers nextForItem's own closed
// switch default: a type none of the three template branches claims must
// fail the call instead of silently falling through to one of them.
func TestNextForItemRefusesAnUnknownInputType(t *testing.T) {
	c := conv()
	ic := ItemContext{Conv: c, Profile: profile(), Tools: Tooling{AllowedTools: "Read", Mode: agentopsv1alpha1.ToolsModeMerge}}
	item := state.InputItem{ID: "i1", Type: "no-such-type", Payload: "x"}

	_, err := NextForItem(ic, inlineResolver, now, item)
	if err == nil {
		t.Fatal("want an error for an unknown input type, got nil")
	}
	if !strings.Contains(err.Error(), "unknown input type") {
		t.Fatalf("err = %v, want it naming the unknown input type", err)
	}
}

var errDispatchResolveBoom = errors.New("resolve boom")

func failingResolver(state.InputItem) (string, error) { return "", errDispatchResolveBoom }

// TestNextForItemPropagatesAResolverFailure covers each of the three
// template branches' own payload-resolution error wrap (nextForTaskOrJob,
// nextForAlert, nextForReplyOrRecurrence): a PayloadResolver failure (e.g.
// a PayloadRef blob the bus can no longer read) must fail the unit, never
// render a template around an empty payload.
func TestNextForItemPropagatesAResolverFailure(t *testing.T) {
	cases := []struct {
		name string
		typ  string
	}{
		{"task", state.InputTask},
		{"job", state.InputJob},
		{"alert", state.InputAlert},
		{"reply", state.InputReply},
		{"recurrence", state.InputRecurrence},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := conv()
			ic := ItemContext{Conv: c, Profile: profile(), Tools: Tooling{AllowedTools: "Read", Mode: agentopsv1alpha1.ToolsModeMerge}}
			item := state.InputItem{ID: "i1", Type: tc.typ, Payload: "x"}

			_, err := NextForItem(ic, failingResolver, now, item)
			if !errors.Is(err, errDispatchResolveBoom) {
				t.Fatalf("%s: err = %v, want it wrapping the resolver failure", tc.name, err)
			}
		})
	}
}
