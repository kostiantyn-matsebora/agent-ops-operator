package runtimes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

const moduleNS = "agent-ops"

var bootstrap = runtimes.Config{
	Image: "runtime:1", ServiceAccount: "agentops-runtime", ControlURL: "http://manager:8080",
	IdleTTLMinutes: 5, ContextPVC: "agentops-context", WorkspacePVC: "agentops-workspace",
}

func seeded(t *testing.T) (runtimes.Deps, *state.ConversationRecord) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	profile := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: "ops", Namespace: moduleNS}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(profile).Build()

	conversations := modtest.NewMemoryCollection(state.StoreDeclarations.Conversations)
	conv := state.ConversationRecord{Name: "fox-1", ID: "uid-fox-1", ProfileRef: "ops"}
	if _, _, err := conversations.Create(context.Background(), state.Key(conv.Name), conv); err != nil {
		t.Fatal(err)
	}
	return runtimes.Deps{
		Reader: c, Namespaces: kernel.Namespaces{Control: moduleNS, Conversations: moduleNS},
		Conversations: conversations, Runtime: bootstrap, MasterToken: "master",
	}, &conv
}

func composed(t *testing.T) (*modtest.Host, *state.ConversationRecord) {
	t.Helper()
	deps, conv := seeded(t)
	h := modtest.New(t)
	h.Compose(runtimes.Name, runtimes.Entry(deps))
	return h, conv
}

func TestTheRuntimesModuleStartsAloneAndResolvesTheBootstrapBackend(t *testing.T) {
	h, conv := composed(t)
	got, err := modtest.Ask[contract.ResolveRuntime, contract.Backend](h, runtimes.Name,
		contract.ResolveRuntime{ConversationID: conv.ID})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	b := got.Data
	if b.Image != "runtime:1" || b.ContextClaim != "agentops-context" || !b.ContinuityPossible {
		t.Fatalf("a conversation naming no runtime resolves to the bootstrap config: %+v", b)
	}
}

func TestAConversationThatIsGoneIsNotFound(t *testing.T) {
	h, _ := composed(t)
	_, err := modtest.Ask[contract.ResolveRuntime, contract.Backend](h, runtimes.Name,
		contract.ResolveRuntime{ConversationID: "no-such"})
	var ce *cqrs.Error
	if !errors.As(err, &ce) || ce.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
	_, err = modtest.Ask[contract.ResolveRuntime, contract.Backend](h, runtimes.Name, contract.ResolveRuntime{})
	if !errors.As(err, &ce) || ce.Code != cqrs.CodeInvalidCommand {
		t.Fatalf("a missing ID is an invalid command, got %v", err)
	}
}

// The pod the query answers is the pod the builder builds: the same bytes. This
// is the byte-identical proof across the move — the manifest of the query is the
// serialization of runtimepod.Build over the same inputs, and the pod fixtures
// of runtimepod pin what Build itself renders.
func TestTheBuildQueryAnswersTheBuilderPodByteForByte(t *testing.T) {
	deps, conv := seeded(t)
	h := modtest.New(t)
	h.Compose(runtimes.Name, runtimes.Entry(deps))
	got, err := modtest.Ask[contract.BuildPod, contract.PodBuilt](h, runtimes.Name,
		contract.BuildPod{ConversationID: conv.ID, MCPConfigMap: "agentops-mcp-conv-fox-1"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	resolved, err := runtimepod.ResolveFor(context.Background(), deps.Reader, deps.Conversations, moduleNS, conv, bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(runtimepod.Build(conv, &agentopsv1alpha1.AgentProfile{}, mcpcompile.Result{JSON: `{"mcpServers":{}}`},
		"agentops-mcp-conv-fox-1", resolved, "master"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data.Manifest, want) {
		t.Fatalf("the query's pod differs from the builder's:\n query   %s\n builder %s", got.Data.Manifest, want)
	}
	if got.Data.Name != kernel.PodName(conv.Name) {
		t.Fatalf("pod name %q", got.Data.Name)
	}
	var pod corev1.Pod
	if err := json.Unmarshal(got.Data.Manifest, &pod); err != nil || pod.Labels[kernel.LabelConversationID] != conv.ID {
		t.Fatalf("the manifest decodes to the conversation's pod: %v %v", err, pod.Labels)
	}
}

func TestTheBuildQueryDropsTheContextWhenItIsLost(t *testing.T) {
	h, conv := composed(t)
	got, err := modtest.Ask[contract.BuildPod, contract.PodBuilt](h, runtimes.Name,
		contract.BuildPod{ConversationID: conv.ID, ContextLost: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Data.Backend.ContextClaim != "" || got.Data.Backend.ContinuityPossible {
		t.Fatalf("a lost context starts the pod without its volume: %+v", got.Data.Backend)
	}
}

func TestTheSnapshotQueryFreezesWhatTheCapabilityNamed(t *testing.T) {
	h, _ := composed(t)
	got, err := modtest.Ask[contract.SnapshotExecution, contract.ExecutionSnapshot](h, runtimes.Name,
		contract.SnapshotExecution{
			Pipeline: "ha-ops", ServiceAccountName: "ops-sa", RuntimeRef: "custom",
			Context: &contract.PersistenceBinding{VolumeName: "pv"},
		})
	if err != nil {
		t.Fatal(err)
	}
	want := contract.ExecutionSnapshot{
		RuntimeRef: "custom", ServiceAccountName: "ops-sa",
		ContextClaim: kernel.PipelineClaimName("ha-ops", kernel.VolumeContext), WorkspaceClaim: "agentops-workspace",
	}
	if got.Data != want {
		t.Fatalf("got %+v, want %+v", got.Data, want)
	}
}

func TestAnAbsentRuntimesModuleRefuses(t *testing.T) {
	h := modtest.New(t) // nothing composed
	_, err := modtest.Ask[contract.ResolveRuntime, contract.Backend](h, runtimes.Name, contract.ResolveRuntime{ConversationID: "c"})
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("a call to an absent module must refuse with ErrModuleAbsent, got %v", err)
	}
}

func TestTheRuntimesModuleRefusesToComposeWithoutItsDependencies(t *testing.T) {
	if _, err := runtimes.Entry(runtimes.Deps{})(modtest.New(t).Env()); err == nil {
		t.Fatal("an entry missing its reader and store must fail at composition, not at the first call")
	}
}

func TestTheWorkspaceClaimRuleAnswersAgainstTheReleaseDefaults(t *testing.T) {
	claim := runtimes.WorkspaceClaim(bootstrap)
	if got := claim("any", nil); got != "agentops-workspace" {
		t.Fatalf("an unbound route takes the release default, got %q", got)
	}
}
