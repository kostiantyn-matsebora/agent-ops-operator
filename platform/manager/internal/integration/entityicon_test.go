// entity-icons, task 10.1: admission-time enforcement of `+kubebuilder:
// validation:MaxLength=256` on the Icon field. Exactly the kind of CRD-schema
// enforcement a unit test (no API server) cannot exercise — see
// signalsource_attributefilters_test.go for the same pattern on a different
// field.
package integration

import (
	"context"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// overLengthIcon is 257 characters — one past the +kubebuilder:validation:
// MaxLength=256 marker every one of the eleven authored kinds carries.
var overLengthIcon = strings.Repeat("x", 257)

// iconBearingKind builds a minimally valid object of one of the eleven
// authored kinds, with Icon set to whatever the caller passes — just enough
// to isolate the Icon field's own validation from every other required
// field each kind carries.
type iconBearingKind struct {
	name  string
	build func(icon string) client.Object
}

func iconBearingKinds(suffix string) []iconBearingKind {
	return []iconBearingKind{
		{"Pipeline", func(icon string) client.Object {
			o := &agentopsv1alpha1.Pipeline{}
			o.Name, o.Namespace = "icon-"+suffix+"-pipeline", ns
			o.Spec.Icon = icon
			return o
		}},
		{"Coordinator", func(icon string) client.Object {
			o := &agentopsv1alpha1.Coordinator{}
			o.Name, o.Namespace = "icon-"+suffix+"-coordinator", ns
			o.Spec.Icon = icon
			return o
		}},
		{"AgentCapability", func(icon string) client.Object {
			o := &agentopsv1alpha1.AgentCapability{}
			o.Name, o.Namespace = "icon-"+suffix+"-agentcapability", ns
			o.Spec.Icon = icon
			return o
		}},
		{"AgentProfile", func(icon string) client.Object {
			o := &agentopsv1alpha1.AgentProfile{}
			o.Name, o.Namespace = "icon-"+suffix+"-agentprofile", ns
			o.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
			o.Spec.Icon = icon
			return o
		}},
		{"AgentRuntime", func(icon string) client.Object {
			o := &agentopsv1alpha1.AgentRuntime{}
			o.Name, o.Namespace = "icon-"+suffix+"-agentruntime", ns
			o.Spec.Image = "busybox:stub"
			o.Spec.Icon = icon
			return o
		}},
		{"Channel", func(icon string) client.Object {
			o := &agentopsv1alpha1.Channel{}
			o.Name, o.Namespace = "icon-"+suffix+"-channel", ns
			o.Spec.Adapter = "icon-test-adapter"
			o.Spec.Icon = icon
			return o
		}},
		{"ChannelAdapter", func(icon string) client.Object {
			o := &agentopsv1alpha1.ChannelAdapter{}
			o.Name, o.Namespace = "icon-"+suffix+"-channeladapter", ns
			o.Spec.Image = "example/adapter:1"
			o.Spec.Icon = icon
			return o
		}},
		{"SignalSource", func(icon string) client.Object {
			o := &agentopsv1alpha1.SignalSource{}
			o.Name, o.Namespace = "icon-"+suffix+"-signalsource", ns
			o.Spec.Adapter = "icon-test-adapter"
			o.Spec.Icon = icon
			return o
		}},
		{"SignalAdapter", func(icon string) client.Object {
			o := &agentopsv1alpha1.SignalAdapter{}
			o.Name, o.Namespace = "icon-"+suffix+"-signaladapter", ns
			o.Spec.Image = "example/adapter:1"
			o.Spec.Icon = icon
			return o
		}},
		{"MCPToolset", func(icon string) client.Object {
			o := &agentopsv1alpha1.MCPToolset{}
			o.Name, o.Namespace = "icon-"+suffix+"-mcptoolset", ns
			o.Spec.Tools = []string{"Bash"}
			o.Spec.Icon = icon
			return o
		}},
		{"MCPConfig", func(icon string) client.Object {
			o := &agentopsv1alpha1.MCPConfig{}
			o.Name, o.Namespace = "icon-"+suffix+"-mcpconfig", ns
			o.Spec.Servers = map[string]agentopsv1alpha1.MCPServer{
				"logs": {Type: "sse", URL: "http://logs.example/sse"},
			}
			o.Spec.Icon = icon
			return o
		}},
	}
}

// TestIconRejectsOverLengthOnEveryAuthoredKind pins the admission-time
// MaxLength=256 enforcement on each of the eleven authored kinds — a
// unit test cannot reach the API server, so this is the one tier that can.
func TestIconRejectsOverLengthOnEveryAuthoredKind(t *testing.T) {
	ctx := context.Background()
	for _, k := range iconBearingKinds("over") {
		t.Run(k.name, func(t *testing.T) {
			obj := k.build(overLengthIcon)
			err := k8sClient.Create(ctx, obj)
			if err == nil {
				t.Fatalf("%s: want the API server to refuse a 257-character icon, got no error", k.name)
			}
			if !apierrors.IsInvalid(err) {
				t.Fatalf("%s: want a validation error, got %v", k.name, err)
			}
		})
	}
}

// TestIconAtTheLimitIsAdmittedOnEveryAuthoredKind is the boundary's other
// side: exactly 256 characters is accepted, on every authored kind.
func TestIconAtTheLimitIsAdmittedOnEveryAuthoredKind(t *testing.T) {
	ctx := context.Background()
	atLimit := strings.Repeat("x", 256)
	for _, k := range iconBearingKinds("atlimit") {
		t.Run(k.name, func(t *testing.T) {
			obj := k.build(atLimit)
			if err := k8sClient.Create(ctx, obj); err != nil {
				t.Fatalf("%s: a 256-character icon must be admitted, got %v", k.name, err)
			}
			t.Cleanup(func() { _ = k8sClient.Delete(ctx, obj) })
		})
	}
}
