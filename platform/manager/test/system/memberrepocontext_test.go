//go:build system

// member-shared-workspace, task 10.3: what only a REAL cluster adds to the
// per-runtime suppression behaviour already pinned at each shipped runtime's
// own unit tier (runtimes/pi's node --test for the four combinations of env
// and unit, runtimes/claude, runtimes/claude-cli, runtimes/copilot,
// runtimes/ollama — all landed and tested, task 5.1-5.5) and the work-unit
// field itself (internal/dispatch's golden-fixture test, task 4.1): that a
// Coordinator MEMBER's own `repoContext: omit` entry actually rides, end to
// end, through member creation (`internal/chat.createMember`'s snapshot),
// dispatch and a REAL kubelet-started pod SHAPED as the default `pi` runtime
// — never only as far as an in-process handler call.
//
// This lane runs the STUB image under a dedicated AgentRuntime, exactly as
// runtimepi_test.go's own 9.1-9.5 already do, rather than the real
// `agentops-runtime-pi` image: the chart's own "pi" AgentRuntime CR
// (chart/charts/pi/values.yaml) points at the ghcr-published image, which
// `neededImages` never builds or imports into this pack's cluster, and which
// needs a PI_API_KEY this environment does not carry. Running the real
// vendor binary without one would prove nothing about repoContext and fail
// for an unrelated reason (a missing credential), so it is left for a
// dedicated, credential-gated lane the way runtime-claude's real-runtime
// lane (agent_test.go's requireAgent) is — not written here, since it cannot
// be verified without PI_API_KEY in this environment. What this lane proves
// instead is the one fact only a real cluster can show: the MANAGER's own
// wiring delivers the field correctly to a member's real pod. The
// vendor-side suppression itself (RT-5/RT-5.1) stays pinned where it always
// was.
package system

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// repoContextFrom reads the repoContext value out of the stub's own
// `wiring` directive result (test/stubruntime/main.go's wiringReport,
// extended by this change to echo the field back verbatim).
func repoContextFrom(result string) string {
	const marker = "repoContext=["
	i := strings.Index(result, marker)
	if i < 0 {
		return ""
	}
	rest := result[i+len(marker):]
	j := strings.Index(rest, "]")
	if j < 0 {
		return ""
	}
	return rest[:j]
}

// TestCoordinatorMemberRepoContextOmitRidesToThePiShapedRuntimePod opens two
// members of the SAME capability off the SAME root — one through an entry
// declaring `repoContext: omit`, one through an entry that omits the field
// (reads as `load`) — and asserts the WORK UNIT each member's own real pod
// actually received carries exactly what its entry declared, never the
// other's.
func TestCoordinatorMemberRepoContextOmitRidesToThePiShapedRuntimePod(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	rtName := "pi-repoctx-" + stamp
	mustCreate(t, e.K, piAgentRuntime(rtName))

	domainCap := "e2e-repoctx-domain-" + stamp
	domainCapObj := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: domainCap}}
	domainCapObj.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: ProfileStub}
	domainCapObj.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: rtName}
	mustCreate(t, e.K, domainCapObj)

	srcName := "e2e-repoctx-src-" + stamp
	mustCreate(t, e.K, source(srcName, "e2e", nil))
	entries := []agentopsv1alpha1.CoordinatorAgentEntry{
		{
			Name:          "omit-member",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
			Description:   "a narrow member that must load none of the checkout's repository context",
			RepoContext:   agentopsv1alpha1.RepoContextOmit,
		},
		{
			Name:          "load-member",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
			Description:   "an ordinary member that loads repository context as before this change",
			// RepoContext omitted — reads as "load".
		},
	}
	coordName := "e2e-repoctx-co-" + stamp
	co := coordinatorObj(coordName, ProfileStub, []string{srcName}, entries)
	mustCreate(t, e.K, co)
	if err := waitCoordinatorReady(ctx, e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	fp := "e2e-repoctx-root-" + stamp
	e.PostTask(t, srcName, fp, "echo repoctx-root-"+stamp)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	e.WaitRun(t, root.Name, 1, 3*time.Minute)

	omitMember := e.invokeMember(t, coordName, root.Name, "omit-member", "wiring")
	omitConv := e.waitForConversation(t, omitMember, time.Minute)
	if omitConv.Spec.RepoContext != agentopsv1alpha1.RepoContextOmit {
		t.Fatalf("the omit-member's own record must snapshot repoContext: omit, got %q", omitConv.Spec.RepoContext)
	}
	omitConv = e.WaitRun(t, omitMember, 1, 3*time.Minute)
	omitResult := omitConv.Status.Runs[0].Result
	if omitConv.Status.Runs[0].Status != "succeeded" || repoContextFrom(omitResult) != agentopsv1alpha1.RepoContextOmit {
		t.Fatalf("the omit-member's own work unit must carry repoContext: omit, got %+v", omitConv.Status.Runs[0])
	}

	loadMember := e.invokeMember(t, coordName, root.Name, "load-member", "wiring")
	loadConv := e.WaitRun(t, loadMember, 1, 3*time.Minute)
	loadResult := loadConv.Status.Runs[0].Result
	if loadConv.Status.Runs[0].Status != "succeeded" || repoContextFrom(loadResult) != "" {
		t.Fatalf("an entry that omits repoContext must carry NO field on the unit (reads as load), got %+v", loadConv.Status.Runs[0])
	}
}
