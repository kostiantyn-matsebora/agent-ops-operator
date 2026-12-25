package handler

import (
	"context"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMissingCapabilityRefsAsksTheClusterForEachNamedRef(t *testing.T) {
	prof := &agentopsv1alpha1.AgentProfile{}
	prof.Name, prof.Namespace = "prof", "ns"
	ts := &agentopsv1alpha1.MCPToolset{}
	ts.Name, ts.Namespace = "ts-ok", "ns"
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(prof, ts).Build()

	spec := agentopsv1alpha1.AgentCapabilitySpec{
		ProfileRef: &agentopsv1alpha1.ObjectRef{Name: "prof"},
		RuntimeRef: &agentopsv1alpha1.ObjectRef{Name: "rt-gone"},
		Toolsets: &agentopsv1alpha1.ToolsetBinding{
			Refs: []agentopsv1alpha1.ObjectRef{{Name: "ts-ok"}, {Name: "ts-gone"}},
		},
		MCPConfigs: &agentopsv1alpha1.ToolingBinding{
			Refs: []agentopsv1alpha1.ObjectRef{{Name: "mc-gone"}},
		},
	}
	got := MissingCapabilityRefs(context.Background(), c, "ns", spec)
	want := []string{"agentruntime/rt-gone", "mcptoolset/ts-gone", "mcpconfig/mc-gone"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("missing = %v, want %v", got, want)
	}
	if other := MissingCapabilityRefs(context.Background(), c, "other-ns", spec); len(other) != 5 {
		t.Fatalf("refs resolve in the capability's own namespace only: %v", other)
	}
}

func TestBoundClaimRendersTheEmptyStorageClassAndTheDefaults(t *testing.T) {
	p := &agentopsv1alpha1.Pipeline{}
	p.Name = "pipe"
	claim, err := boundClaim(p, runtimepod.VolumeContext, &agentopsv1alpha1.PersistenceBinding{VolumeName: "pv-1"}, "convs")
	if err != nil {
		t.Fatal(err)
	}
	if claim.Name != "agentops-pipe-context" || claim.Namespace != "convs" {
		t.Fatalf("claim = %s/%s", claim.Namespace, claim.Name)
	}
	if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != "" {
		t.Fatalf("the empty storage class is the point: %v", claim.Spec.StorageClassName)
	}
	if got := claim.Spec.Resources.Requests.Storage().String(); got != defaultBoundClaimSize {
		t.Fatalf("size = %s, want the default %s", got, defaultBoundClaimSize)
	}
	if !reflect.DeepEqual(claim.Spec.AccessModes, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}) {
		t.Fatalf("access modes = %v", claim.Spec.AccessModes)
	}
}

func TestBoundClaimRefusesAMalformedSize(t *testing.T) {
	p := &agentopsv1alpha1.Pipeline{}
	p.Name = "pipe"
	if _, err := boundClaim(p, runtimepod.VolumeWorkspace, &agentopsv1alpha1.PersistenceBinding{VolumeName: "pv", Size: "lots"}, "ns"); err == nil {
		t.Fatal("a size that is not a quantity must be refused with its own error")
	}
}
