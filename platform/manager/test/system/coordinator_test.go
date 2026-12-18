//go:build system

package system

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// Section 11 — coordinator mode (coordinator-deployment-mode) end to end.
//
// What belongs here, per docs/testing.md's tier split: rendering a
// Coordinator, an AgentCapability or the reaper from the chart is a
// RENDERING decision already pinned by the envtest permutation matrix
// (platform/manager/internal/integration/charttemplate_test.go). The
// coordinatorRef-resolution walk and the widened close bound are likewise
// already walked against a REAL API server by
// internal/integration/coordinator_owner_reach_test.go (envtest runs a real
// kube-apiserver, just no kubelet). What is left for THIS tier, and nothing
// below it can decide: starting a real pod for a real member conversation,
// a real cron-adapter pod firing a real admitted signal on its own schedule,
// and the live DEPLOYED manager's `/coordinate/*` surface reached over the
// network with a derived token — the exact path `platform/mcp-aops`
// forwards through in production, never an in-process handler call.
//
// Both lanes are FULL TIER: each starts at least two real conversation pods
// and waits on two dispatch cycles, well past the smoke gate's wall-clock
// budget.

// 11.1 Coordinator mode end to end: an admitted signal on the bundle's
// source opens a root conversation running the chart-rendered (here,
// hand-authored — see coordinator.go's doc comment) Coordinator's own
// capability, that root invokes a domain AgentCapability as a member, and
// the member's result reaches the root back as an ordinary input
// (member-result routing, coordination-loop) — never a side channel.
func TestCoordinatorModeInvokeAndMemberResultRouting(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	const coordName = "e2e-coord-1"
	const domainCap = "e2e-coord-domain"
	const srcName = "e2e-coord-src"

	mustCreate(t, e.K, agentCapability(domainCap, ProfileStub))
	mustCreate(t, e.K, source(srcName, "e2e", nil))
	co := coordinatorObj(coordName, ProfileStub, []string{srcName},
		[]agentopsv1alpha1.CoordinatorAgentEntry{capabilityEntry("domain", domainCap, "handles domain tasks")})
	mustCreate(t, e.K, co)
	if err := waitCoordinatorReady(ctx, e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	// The source claim: an admitted signal opens a conversation naming the
	// Coordinator, exactly as a Pipeline's own claim does.
	fp := "e2e-coord-root-" + stamp
	e.PostTask(t, srcName, fp, "echo coord-root-"+stamp)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	if root.Spec.CoordinatorRef == nil || root.Spec.CoordinatorRef.Name != coordName {
		t.Fatalf("the admitted signal must open a conversation claimed by the Coordinator, got %+v", root.Spec.CoordinatorRef)
	}
	e.WaitRun(t, root.Name, 1, 3*time.Minute)

	// The root — a Coordinator's own uncaused conversation — invokes the
	// domain capability as an ordinary member. A REAL pod backs it.
	member := e.invokeMember(t, coordName, root.Name, "domain", "echo domain-task-"+stamp)
	memberConv := e.waitForConversation(t, member, time.Minute)
	if memberConv.Spec.CausedBy == nil || memberConv.Spec.CausedBy.Parent != string(root.UID) || memberConv.Spec.CausedBy.Entry != "domain" {
		t.Fatalf("the member must carry causedBy naming the root and the invoked entry, got %+v", memberConv.Spec.CausedBy)
	}
	memberConv = e.WaitRun(t, member, 1, 3*time.Minute)
	lastResult := memberConv.Status.Runs[len(memberConv.Status.Runs)-1].Result
	if lastResult != "[stub] domain-task-"+stamp {
		t.Fatalf("the member's own run must have answered its own task, got %q", lastResult)
	}

	// Member-result routing (coordination-loop): the member's result reaches
	// the ROOT as an ordinary routed input — a second run on the root, never
	// a side channel.
	//
	// The scripted root only echoes and makes no move, so the manager also
	// hands its first turn back (move-per-turn). That corrective run can come
	// before or after the member's result, so this waits for the run that
	// CONSUMED the result rather than counting runs.
	waitFor(t, "a root run consuming the member's result", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		if err != nil {
			return false, err
		}
		root = c
		return anyRunInputContains(c, "domain-task-"+stamp), nil
	})
}

// anyRunInputContains reports whether any input of any run of c holds text.
func anyRunInputContains(c *agentopsv1alpha1.Conversation, text string) bool {
	for _, r := range c.Status.Runs {
		for _, in := range r.Inputs {
			if strings.Contains(in.Text, text) {
				return true
			}
		}
	}
	return false
}

// 11.2 + 11.3 The self-heal reaper's survey against a live cluster
// (coordinator-self-heal, coordinator-owner-reach): a real cron-adapter pod
// fires an hourly claim (scheduled every minute here, never waited out for
// real — the same substitution TestCronLane already makes for its own
// Pipeline-claimed cron source) and opens a root running the coordinating
// capability, which invokes the reaper as an ordinary member — real
// kubelet-backed pods on both sides. The reaper then lists its own
// Coordinator's open roots, and the ANCESTOR-ROOT EXCLUSION
// (coordinator-owner-reach: "the caller's own ancestor root is excluded") is
// asserted against REAL conversation objects the real controller built,
// reached through the LIVE deployed manager over the network — the one
// thing beyond what internal/integration/coordinator_owner_reach_test.go
// already pins against envtest's in-process handler call.
//
// The reaper itself re-invokes the incident's domain capability to re-check
// it ("SHALL invoke the SAME domain AgentCapability entry named in that
// root's members field") — an ordinary `causedBy` member invoking a sibling
// entry of the Coordinator it resolves to, never only the coordinating root.
// `handleCoordinateInvoke` / `chat.Router.InvokeMember` resolve the caller
// via the SAME `ResolveActingCoordinator` walk `callerActingForCoordinator`
// already uses for `close` and `list_open_roots` (coordinator-owner-reach,
// design D-A), so this reaches the manager exactly as `close` and
// `list_open_roots` do below.
func TestCoordinatorSelfHealSurveyExcludesAncestorRoot(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	const coordName = "e2e-coord-heal"
	const reaperCap = "e2e-heal-reaper"
	const domainCap = "e2e-heal-domain"
	const cronSrc = "e2e-heal-cron"
	const incidentSrc = "e2e-heal-incident-src"

	mustCreate(t, e.K, agentCapability(reaperCap, ProfileStub))
	mustCreate(t, e.K, agentCapability(domainCap, ProfileStub))
	// The hourly cron claim (coordinator-self-heal, design D-E) — scheduled
	// every minute, never waited out for real.
	mustCreate(t, e.K, source(cronSrc, AdapterCron, map[string]any{
		"schedule": "* * * * *", "input": "echo cron-heal-tick-" + stamp, "title": "e2e-heal-cron-" + stamp,
	}))
	mustCreate(t, e.K, source(incidentSrc, "e2e", nil))
	co := coordinatorObj(coordName, ProfileStub, []string{cronSrc, incidentSrc}, []agentopsv1alpha1.CoordinatorAgentEntry{
		capabilityEntry("reaper", reaperCap, "surveys open roots and closes healed ones"),
		capabilityEntry("domain-agent", domainCap, "investigates and re-checks the domain incident"),
	})
	mustCreate(t, e.K, co)
	if err := waitCoordinatorReady(ctx, e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	// An ordinary "incident" root on the SAME Coordinator — the open sibling
	// root the reaper's survey must find and, eventually, close.
	incidentFP := "e2e-heal-incident-" + stamp
	e.PostTask(t, incidentSrc, incidentFP, "echo incident-"+stamp)
	incident := e.ConversationFor(t, incidentFP, 2*time.Minute)
	if incident.Spec.CoordinatorRef == nil || incident.Spec.CoordinatorRef.Name != coordName {
		t.Fatalf("the incident must be claimed by the Coordinator, got %+v", incident.Spec.CoordinatorRef)
	}
	e.WaitRun(t, incident.Name, 1, 3*time.Minute)
	// The incident's own original investigation: an ordinary invoke from a
	// real root (allowed today), populating `members` with "domain-agent"
	// for the reaper's survey to read back
	// (coordinator-owner-reach: list_open_roots' `members` projection).
	investigator := e.invokeMember(t, coordName, incident.Name, "domain-agent", "echo investigating-"+stamp)
	e.WaitRun(t, investigator, 1, 3*time.Minute)

	// The REAL cron adapter fires its real schedule and admits a signal the
	// Coordinator claims — a genuinely kubelet-backed root, not a posted
	// stand-in.
	cronRoot := waitForCronRoot(ctx, t, e, cronSrc)
	if cronRoot.Spec.CoordinatorRef == nil || cronRoot.Spec.CoordinatorRef.Name != coordName {
		t.Fatalf("the cron-triggered root must be claimed by the Coordinator, got %+v", cronRoot.Spec.CoordinatorRef)
	}
	e.WaitRun(t, cronRoot.Name, 1, 3*time.Minute)

	// Design D-E: the coordinating agent recognises the cron signal and
	// invokes the reaper. A real member, a real pod.
	reaperName := e.invokeMember(t, coordName, cronRoot.Name, "reaper", "echo survey-"+stamp)
	e.WaitRun(t, reaperName, 1, 3*time.Minute)

	// The reaper's own survey: list_open_roots over its OWN
	// coordinator:<name>:<reaper> token, resolved by walking causedBy to the
	// cron-triggered root exactly as design D-A specifies — against REAL
	// conversation objects the controller built, over the LIVE deployed
	// manager reached through its Service.
	reaperToken := coordinatorToken(e, coordName, reaperName)
	code, out := e.coordinateCall(t, "/coordinate/open-roots", reaperToken, map[string]any{"conversation": string(e.waitForConversation(t, reaperName, time.Minute).UID)})
	if code != 200 {
		t.Fatalf("list_open_roots: %d %v", code, out)
	}
	assertOpenRootsSurvey(t, out, incident.Name, cronRoot.Name)

	// The reaper re-invokes the incident's own domain-agent entry to re-check
	// it, as a plain member of the cron-triggered root — scripted here to
	// report the condition cleared.
	healCode, healOut := e.coordinateCall(t, "/coordinate/invoke", reaperToken,
		map[string]any{"conversation": string(e.waitForConversation(t, reaperName, time.Minute).UID), "agent": "domain-agent", "task": "echo healed-" + stamp})
	if healCode != 200 {
		t.Fatalf("reaper re-check invoke refused (%d %v)", healCode, healOut)
	}
	healedMember, _ := healOut["member"].(string)
	e.WaitRun(t, healedMember, 1, 3*time.Minute)

	// Once the re-check reports healed, the reaper closes the incident root
	// through the WIDENED close bound (coordinator-owner-reach design D-B) —
	// never the ordinary bound, since the incident is a sibling the reaper
	// did not directly cause.
	closeCode, closeOut := e.coordinateCall(t, "/coordinate/close", reaperToken,
		map[string]any{"conversation": string(e.waitForConversation(t, reaperName, time.Minute).UID), "target": incident.Name, "reason": "resolved by the reaper's re-check"})
	if closeCode != 200 {
		t.Fatalf("reaper close of the healed incident root: %d %v", closeCode, closeOut)
	}
	waitFor(t, "the incident root to close", time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, incident.Name)
		if err != nil {
			return false, err
		}
		return c.Status.Phase == agentopsv1alpha1.ConversationClosed, nil
	})

	// And the reaper must never be able to close its OWN ancestor root
	// (coordinator-owner-reach: "the reaper cannot end its own existence by
	// closing the root that invoked it").
	requireOwnRootCloseRefused(t, ctx, e, reaperToken, reaperName, cronRoot.Name)
}

// requireOwnRootCloseRefused asks the reaper to close its own ancestor root
// and requires the accepted task to die once and the root to stay open.
func requireOwnRootCloseRefused(t *testing.T, ctx context.Context, e *Env, reaperToken, reaperName, rootName string) {
	t.Helper()
	ownCode, ownOut := e.coordinateCall(t, "/coordinate/close", reaperToken,
		map[string]any{"conversation": string(e.waitForConversation(t, reaperName, time.Minute).UID), "target": rootName, "reason": "trying to close my own root"})
	// The scope check runs INSIDE the queued task (async-command-bus), so the
	// call is accepted and the refusal is the task's own terminal outcome: it
	// goes dead, never retried, and the root is never closed.
	if ownCode != 200 {
		t.Fatalf("want the close of the reaper's own ancestor root accepted (200) and refused by its task, got %d %v", ownCode, ownOut)
	}
	ids, _ := ownOut["taskIds"].([]any)
	if len(ids) != 1 {
		t.Fatalf("want one task for the accepted close, got %v", ownOut)
	}
	ownTask, _ := ids[0].(string)
	dead := waitTaskState(t, e, bearerPrefix+e.Values.AdapterToken, ownTask, "dead", 2*time.Minute)
	if dead.Attempt > 1 {
		t.Fatalf("a refusal on scope is terminal and must not be retried, task ran %d attempts: %+v", dead.Attempt, dead)
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		c, err := e.K.Conversation(ctx, rootName)
		if err != nil {
			t.Fatal(err)
		}
		if c.Status.Phase == agentopsv1alpha1.ConversationClosed {
			t.Fatalf("the reaper closed its own ancestor root %s", rootName)
		}
	}
}

// 11.4 The console's close/delete cascade against a REAL coordinator tree
// (conversation-close, console-conversation-tree): closing the root through
// the console's bulk-close surface cascades to a LIVE member — real
// reconciler-driven pod teardown, which is exactly the kind of thing
// envtest's fake-less-kubelet world cannot observe (docs/testing.md gives the
// kubelet to this tier alone) — and deleting the Closed root through the same
// surface removes the member too, never orphaning it.
func TestCoordinatorCloseAndDeleteCascadeThroughConsole(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	const coordName = "e2e-coord-cascade"
	const domainCap = "e2e-coord-cascade-domain"
	const srcName = "e2e-coord-cascade-src"

	mustCreate(t, e.K, agentCapability(domainCap, ProfileStub))
	mustCreate(t, e.K, source(srcName, "e2e", nil))
	co := coordinatorObjWithChannels(coordName, ProfileStub, []string{srcName}, []string{ChannelConsole},
		[]agentopsv1alpha1.CoordinatorAgentEntry{capabilityEntry("domain", domainCap, "handles domain tasks")})
	mustCreate(t, e.K, co)
	if err := waitCoordinatorReady(ctx, e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	fp := "e2e-coord-cascade-root-" + stamp
	e.PostTask(t, srcName, fp, "echo cascade-root-"+stamp)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	e.WaitRun(t, root.Name, 1, 3*time.Minute)
	waitFor(t, "the root's console thread bound (coordinator-unconditional-channels)", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		return err == nil && len(c.Status.Threads) >= 1, err
	})

	// A LIVE member — a real pod, still present (idle, not yet evicted) when
	// the cascade below reaches it.
	member := e.invokeMember(t, coordName, root.Name, "domain", "echo cascade-member-"+stamp)
	e.WaitRun(t, member, 1, 3*time.Minute)

	memberPodName := types.NamespacedName{Namespace: ConversationsNamespace, Name: runtimepod.PodName(member)}
	waitFor(t, "the member's runtime pod to exist", time.Minute, func() (bool, error) {
		var pod corev1.Pod
		return e.K.Get(ctx, memberPodName, &pod) == nil, nil
	})

	// The member's result is an input of the root, and the root's turn on it
	// (and the move-per-turn nudge after it) is a run the console refuses to
	// abandon. Close the root once it has settled, not while it works: the
	// member's own finished run says nothing about the root's.
	settled := 0
	waitFor(t, "the root to settle after its member's result", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		if err != nil {
			return false, err
		}
		if c.Status.Inflight != nil || c.Status.Phase != agentopsv1alpha1.ConversationIdle {
			settled = 0
			return false, nil
		}
		settled++
		return settled >= 3, nil // idle on three consecutive looks, two seconds apart
	})

	// Close the ROOT ALONE through the console's bulk-close surface — never
	// the member — and let the cascade find it.
	closeBody, _ := json.Marshal(map[string]any{"names": []string{root.Name}})
	if code, out := e.do(t, "POST", e.Console.URL()+"/api/conversations/close", closeBody, "Bearer "+e.Values.UIToken); code/100 != 2 || !strings.Contains(out, `"closed":1`) {
		t.Fatalf("bulk close the root: %d %s", code, out)
	}

	waitFor(t, "the root closed", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		return err == nil && c.Status.Phase == agentopsv1alpha1.ConversationClosed, err
	})
	waitFor(t, "the cascade closes the live member too", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, member)
		return err == nil && c.Status.Phase == agentopsv1alpha1.ConversationClosed, err
	})
	// The REAL, reconciler-driven teardown: the member's runtime pod is gone,
	// not merely its phase flipped.
	waitFor(t, "the member's runtime pod torn down by the real reconciler/kubelet", 2*time.Minute, func() (bool, error) {
		var pod corev1.Pod
		err := e.K.Get(ctx, memberPodName, &pod)
		return apierrors.IsNotFound(err), nil
	})

	// The console learns of the close through the manager's /state feed, one
	// hop behind the object itself, and refuses to delete what its own view
	// still shows open ("close it first"). Wait for ITS view of the root.
	waitFor(t, "the console to show the root closed", time.Minute, func() (bool, error) {
		code, out := e.do(t, "GET", e.Console.URL()+"/api/conversations/"+root.Name, nil, "Bearer "+e.Values.UIToken)
		return code/100 == 2 && strings.Contains(out, `"phase":"Closed"`), nil
	})

	// Delete cascades too: deleting the now-Closed root through the SAME
	// console surface removes the member as well.
	if code, out := e.do(t, "POST", e.Console.URL()+"/api/conversations/delete", closeBody, "Bearer "+e.Values.UIToken); code/100 != 2 || !strings.Contains(out, `"deleted":1`) {
		t.Fatalf("bulk delete the root: %d %s", code, out)
	}
	waitFor(t, "the root object gone", 3*time.Minute, func() (bool, error) {
		_, err := e.K.Conversation(ctx, root.Name)
		return err != nil, nil
	})
	waitFor(t, "the cascade-deleted member gone too — never left orphaned", 3*time.Minute, func() (bool, error) {
		_, err := e.K.Conversation(ctx, member)
		return err != nil, nil
	})
}

// waitForCronRoot waits for the conversation the cron source's signal opened.
func waitForCronRoot(ctx context.Context, t *testing.T, e *Env, cronSrc string) *agentopsv1alpha1.Conversation {
	t.Helper()
	var cronRoot *agentopsv1alpha1.Conversation
	waitFor(t, "a conversation from the self-heal cron source", 4*time.Minute, func() (bool, error) {
		items, err := e.K.Conversations(ctx)
		if err != nil {
			return false, err
		}
		for i := range items {
			c := &items[i]
			if c.Spec.Signal != nil && c.Spec.Signal.SourceRef != nil && c.Spec.Signal.SourceRef.Name == cronSrc {
				cronRoot = c
				return true, nil
			}
		}
		return false, nil
	})
	return cronRoot
}

// assertOpenRootsSurvey checks a list_open_roots answer: it names the incident
// sibling with its domain-agent member and excludes the caller's ancestor root.
func assertOpenRootsSurvey(t *testing.T, out map[string]any, incident, ancestor string) {
	t.Helper()
	roots, _ := out["roots"].([]any)
	var sawIncident, sawOwnAncestor bool
	var incidentMembers []string
	for _, r := range roots {
		root, _ := r.(map[string]any)
		switch name, _ := root["name"].(string); name {
		case incident:
			sawIncident = true
			incidentMembers = stringMembers(root["members"])
		case ancestor:
			sawOwnAncestor = true
		}
	}
	if !sawIncident {
		t.Fatalf("list_open_roots must return the open incident sibling root, got %v", roots)
	}
	if sawOwnAncestor {
		t.Fatalf("list_open_roots must EXCLUDE the reaper's own ancestor root (the cron-triggered root), got %v", roots)
	}
	if len(incidentMembers) == 0 || incidentMembers[0] != "domain-agent" {
		t.Fatalf("the incident root's members projection must name its domain-agent entry, got %v", incidentMembers)
	}
}

// stringMembers reads a decoded JSON array of strings, skipping anything else.
func stringMembers(v any) []string {
	var out []string
	ms, _ := v.([]any)
	for _, m := range ms {
		if s, ok := m.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Move-per-turn (coordinator-move-per-turn, coordination-loop: every root
// turn ends in a move). The stub runtime calls no aops verb of its own, so a
// scripted run is a run WITHOUT a move, and a move is made the way the rest of
// this file makes one: the manager's own /coordinate/* surface with the
// caller's derived token, here while the caller's run is still inflight (the
// stub's `hold` directive is that window).

// managerInputs counts the inputs of origin `manager` a conversation holds,
// consumed (recorded on a run) and still queued alike.
func managerInputs(c *agentopsv1alpha1.Conversation) []string {
	var texts []string
	for _, r := range c.Status.Runs {
		for _, in := range r.Inputs {
			if in.Origin == agentopsv1alpha1.OriginManager {
				texts = append(texts, in.Text)
			}
		}
	}
	for _, in := range c.Spec.Inputs {
		if in.Origin != nil && in.Origin.Kind == agentopsv1alpha1.OriginManager {
			texts = append(texts, in.ID)
		}
	}
	return texts
}

// moveLane creates a Ready Coordinator with one domain entry over a fresh
// signal source and returns its name and source.
func moveLane(t *testing.T, e *Env, suffix string) (coordName, srcName string) {
	t.Helper()
	coordName, srcName = "e2e-move-"+suffix, "e2e-move-src-"+suffix
	domainCap := "e2e-move-domain-" + suffix
	mustCreate(t, e.K, agentCapability(domainCap, ProfileStub))
	mustCreate(t, e.K, source(srcName, "e2e", nil))
	mustCreate(t, e.K, coordinatorObj(coordName, ProfileStub, []string{srcName},
		[]agentopsv1alpha1.CoordinatorAgentEntry{capabilityEntry("domain", domainCap, "handles domain tasks")}))
	if err := waitCoordinatorReady(context.Background(), e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	return coordName, srcName
}

// A root whose runs call no verb and answer no person is handed its turn back
// once, then escalated: one manager-origin input, a second run, escalation on
// the second miss, and no third turn.
func TestCoordinatorRootWithNoMoveIsHandedBackOnceThenEscalated(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	_, srcName := moveLane(t, e, "miss-"+stamp[len(stamp)-6:])

	fp := "e2e-move-miss-" + stamp
	e.PostTask(t, srcName, fp, "echo no-move-"+stamp)
	root := e.ConversationFor(t, fp, 2*time.Minute)

	// After the first run: exactly one corrective input, named for the rule.
	waitFor(t, "the first run recorded", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		return err == nil && len(c.Status.Runs) >= 1 && c.Status.Runs[0].FinishedAt != nil, err
	})
	waitFor(t, "exactly one manager-origin input after the first miss", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		return err == nil && len(managerInputs(c)) == 1, err
	})
	// The corrective input is dispatched as the next run, and is all that run
	// consumes (the second miss in a row). The stub answers in seconds, so the
	// second run can finish before this test looks: what is asserted is what
	// each run consumed, never the instant between them.
	c := e.WaitRun(t, root.Name, 2, 3*time.Minute)
	if got := c.Status.Runs[0].Inputs; len(got) != 1 || got[0].Origin == agentopsv1alpha1.OriginManager {
		t.Fatalf("the first run must consume the signal and not a corrective input, got %+v", got)
	}
	if got := len(c.Status.Runs[1].Inputs); got != 1 || c.Status.Runs[1].Inputs[0].Origin != agentopsv1alpha1.OriginManager {
		t.Fatalf("the second run must consume exactly the manager-origin corrective input, got %+v", c.Status.Runs[1].Inputs)
	}

	// The second miss escalates with a digest naming two turns without a move.
	waitFor(t, "the root escalated after the second miss", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		return err == nil && c.Status.EscalatedAt != nil, err
	})
	c, err := e.K.Conversation(ctx, root.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Status.EscalationMessage, "two turns") {
		t.Fatalf("the digest must say two turns ended without a move, got %q", c.Status.EscalationMessage)
	}
	if n := len(managerInputs(c)); n != 1 {
		t.Fatalf("no further corrective input after the escalation, got %d manager-origin inputs", n)
	}
	if finished := len(c.Status.Runs); finished != 2 {
		t.Fatalf("no third turn after the escalation, got %d runs", finished)
	}
}

// A root whose run makes a move (an invoke, accepted while that run is
// inflight) is not handed anything back, and its inflight entry is gone when
// the run completes.
func TestCoordinatorRootThatInvokesGetsNoCorrectiveInput(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, srcName := moveLane(t, e, "moved-"+stamp[len(stamp)-6:])

	fp := "e2e-move-moved-" + stamp
	e.PostTask(t, srcName, fp, "hold 30 moving-"+stamp)
	root := e.ConversationFor(t, fp, 2*time.Minute)

	// Wait for the run to be inflight, then make the move inside its window.
	var runID string
	waitFor(t, "the root's run inflight", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		if err != nil || c.Status.Inflight == nil {
			return false, err
		}
		runID = c.Status.Inflight.RunID
		return true, nil
	})
	e.invokeMember(t, coordName, root.Name, "domain", "echo moved-member-"+stamp)

	// Run 1 invoked, so it is not handed back. The member's result then reaches
	// the root as run 2, and THAT run (the stub makes no move on it) is the one
	// that is judged. What proves run 1 was not judged is that run 2 consumed
	// the member's result and not a corrective input.
	c := e.WaitRun(t, root.Name, 2, 3*time.Minute)
	if got := c.Status.Runs[1].Inputs; len(got) != 1 || got[0].Origin != agentopsv1alpha1.OriginMember {
		t.Fatalf("the turn that invoked must not be handed back: run 2 should consume the member's result, got %+v", got)
	}
	if c.Status.Inflight != nil && c.Status.Inflight.RunID == runID {
		t.Fatalf("the finished run's inflight entry must be cleared, got %+v", c.Status.Inflight)
	}
}

// Closing a root closes its live member first: the member's closedAt is no
// later than the root's, and both carry the one reason.
func TestCoordinatorCloseEndsLiveMemberBeforeRoot(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, srcName := moveLane(t, e, "close-"+stamp[len(stamp)-6:])

	fp := "e2e-move-close-" + stamp
	e.PostTask(t, srcName, fp, "echo close-root-"+stamp)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	e.WaitRun(t, root.Name, 1, 3*time.Minute)
	member := e.invokeMember(t, coordName, root.Name, "domain", "echo close-member-"+stamp)
	e.WaitRun(t, member, 1, 3*time.Minute)

	const reason = "children-first close under test"
	code, out := e.coordinateCall(t, "/coordinate/close", coordinatorToken(e, coordName, root.Name),
		map[string]any{"conversation": string(root.UID), "target": root.Name, "reason": reason})
	if code != 200 {
		t.Fatalf("close the root: %d %v", code, out)
	}

	var rootC, memberC *agentopsv1alpha1.Conversation
	waitFor(t, "root and member both Closed", 2*time.Minute, func() (bool, error) {
		r, err := e.K.Conversation(ctx, root.Name)
		if err != nil {
			return false, err
		}
		m, err := e.K.Conversation(ctx, member)
		if err != nil {
			return false, err
		}
		rootC, memberC = r, m
		return r.Status.Phase == agentopsv1alpha1.ConversationClosed &&
			m.Status.Phase == agentopsv1alpha1.ConversationClosed &&
			r.Status.ClosedAt != nil && m.Status.ClosedAt != nil, nil
	})
	if memberC.Status.ClosedAt.After(rootC.Status.ClosedAt.Time) {
		t.Fatalf("the member must close no later than the root: member %v, root %v",
			memberC.Status.ClosedAt, rootC.Status.ClosedAt)
	}
	if memberC.Status.CloseReason != reason || rootC.Status.CloseReason != reason {
		t.Fatalf("both must carry the same reason, member %q, root %q", memberC.Status.CloseReason, rootC.Status.CloseReason)
	}
}
