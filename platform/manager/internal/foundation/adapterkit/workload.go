// Package adapterkit is the adapter machinery shared by the ChannelAdapter and
// SignalAdapter reconcilers: both deploy an out-of-process contract consumer
// with the same security posture (dedicated zero-RBAC SA, no SA token
// automount, derived contract token, kubelet-resolved envFrom credential
// projection, singleton discipline), and both report the same conditions.
// It is foundation: it knows no kind's rules (manager-modulith design D3).
package adapterkit

import (
	"context"
	"fmt"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// ConditionServed is the Served condition type of a Channel or SignalSource:
// a Ready adapter answers for it.
const ConditionServed = "Served"

// Adapter condition types (shared by both adapter kinds).
const (
	// ConditionDeployed: the adapter workload is rendered and owned.
	ConditionDeployed = "Deployed"
	// ConditionReady: the adapter workload is available.
	ConditionReady = "Ready"
	// ReasonServedBy marks an adapter that owns no workload because another
	// adapter's pod serves its identity (SignalAdapter.spec.servedBy). Ready is
	// TRUE with this reason: there is nothing to become available, and reporting
	// "unavailable" for a deliberately workload-less adapter would read as a
	// fault on every dashboard.
	ReasonServedBy = "ServedBy"
	// ConditionSchemaValid: the adapter CR's declared spec.configSchema
	// compiles. Absent when nothing is declared; False never blocks the
	// workload, it only disables downstream config validation for the type.
	ConditionSchemaValid = "SchemaValid"
	// ReasonInvalidSchema: the declared configSchema does not compile.
	ReasonInvalidSchema = "InvalidSchema"

	// ConditionConfigValid reports a served Channel/SignalSource's spec.config
	// against the schema its adapter declares. ADVISORY: absent when nothing is
	// declared, and False never affects Served, projection, or ingestion — the
	// adapter's own Ready report stays authoritative.
	ConditionConfigValid = "ConfigValid"
	// ReasonSchemaValidated: config conforms to the declared schema.
	ReasonSchemaValidated = "SchemaValidated"
	// ReasonSchemaViolation: config violates the declared schema.
	ReasonSchemaViolation = "SchemaViolation"
)

// CredentialEnvPrefix is the deterministic env-name prefix under which a
// Channel's or SignalSource's credential Secret is projected into its adapter
// pod (envFrom, so every key of the Secret appears as <prefix><key> — the
// kubelet resolves values; nothing reads the Secret through the API). Shared
// with httpapi, which advertises it to adapters in the channel/source listing.
func CredentialEnvPrefix(name string) string {
	return "AGENTOPS_CRED_" + sanitizeEnv(name) + "_"
}

// sanitizeEnv maps a Kubernetes object name onto the env-var charset:
// upper-cased, every non-alphanumeric rune becomes '_'. Distinct names may
// collide after sanitization ("home-ops" vs "home.ops") — the reconcilers
// detect that and report it instead of silently overwriting.
func sanitizeEnv(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

// CredentialItem is one credential-bearing CR (a Channel or SignalSource)
// served by an adapter.
type CredentialItem struct {
	Name       string
	SecretName string
}

// ProjectCredentials computes the envFrom projection for the served CRs
// (sorted by name; first wins a sanitized-prefix collision) and returns the
// collision report.
func ProjectCredentials(items []CredentialItem) ([]corev1.EnvFromSource, []string) {
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	byPrefix := map[string]string{}
	var envFrom []corev1.EnvFromSource
	var collisions []string
	for _, item := range items {
		prefix := CredentialEnvPrefix(item.Name)
		if first, taken := byPrefix[prefix]; taken {
			collisions = append(collisions, fmt.Sprintf("%s and %s both map to %s", first, item.Name, prefix))
			continue
		}
		byPrefix[prefix] = item.Name
		envFrom = append(envFrom, corev1.EnvFromSource{
			Prefix:    prefix,
			SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: item.SecretName}},
		})
	}
	return envFrom, collisions
}

// FloorServiceAccountEnv names the bootstrap variable carrying the release's
// FLOOR account — the one the chart always renders, binds nothing to, and
// refuses as a binding target.
//
// IT IS CONFIGURATION, NOT A CONSTANT. The chart owns what the floor is called,
// and a name spelled in two places is the failure `runtimepod.PipelineClaimName`
// already documents: both sides must agree or a pod runs as something nobody
// granted, or nothing at all.
const FloorServiceAccountEnv = "FLOOR_SERVICE_ACCOUNT"

// ResolveServiceAccount picks the identity an adapter workload runs as:
// the account the CR names, or the release floor where it names none.
//
// An EMPTY floor is possible only when the manager was deployed without that
// bootstrap value — an older chart. The pod then names no account and runs as
// the namespace default, which is what it did before this field existed.
func ResolveServiceAccount(declared, floor string) string {
	if declared != "" {
		return declared
	}
	return floor
}

// Workload describes one adapter Deployment to render.
type Workload struct {
	Owner       client.Object // the adapter CR (ownerRef → GC)
	Name        string        // Deployment + ServiceAccount name
	Labels      map[string]string
	SelectorKey string // pod-selector label key (value = adapter CR name)
	Image       string
	Env         []corev1.EnvVar // fully assembled contract env
	EnvFrom     []corev1.EnvFromSource
	Singleton   bool
	Resources   *corev1.ResourceRequirements
	// ServiceAccount is the identity this workload runs as, ALREADY RESOLVED —
	// the CR's `serviceAccountName`, or the release's floor account where it
	// named none. Its token is mounted: an identity a pod never presents to the
	// API server would be a name rather than a boundary.
	//
	// NOTHING HERE CREATES IT. This reconciler was the only one in the project
	// that created a ServiceAccount, and the exception cost what an exception
	// costs — the operator is forbidden from binding RBAC to an adapter, so it
	// was creating accounts it could never grant anything to. On the reference
	// install six existed and one was bound. The chart that grants an adapter
	// renders the account beside the grant.
	ServiceAccount string
}

// EnsureWorkload creates/updates the Deployment for an adapter. It
// creates NO ServiceAccount: `w.ServiceAccount` is a reference the chart owns.
func EnsureWorkload(ctx context.Context, c client.Client, scheme *runtime.Scheme, w Workload) (*appsv1.Deployment, error) {
	deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: w.Name, Namespace: w.Owner.GetNamespace()}}
	_, err := controllerutil.CreateOrUpdate(ctx, c, deploy, func() error {
		deploy.Labels = w.Labels
		replicas := int32(1)
		deploy.Spec.Replicas = &replicas
		deploy.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{w.SelectorKey: w.Owner.GetName()}}
		if w.Singleton {
			// pull-based transports / schedulers: never two instances side by side
			deploy.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		} else {
			deploy.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType}
		}
		// POD_NAMESPACE UNCONDITIONALLY. It is a downward-API field naming the
		// pod's own namespace — not a permission, and never was one. It used to
		// ride along with the token mount, which made one decision look like
		// two.
		automount := true
		env := append(append([]corev1.EnvVar{}, w.Env...), corev1.EnvVar{
			Name: "POD_NAMESPACE",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"},
			},
		})
		container := corev1.Container{
			Name: "adapter", Image: w.Image, Env: env, EnvFrom: w.EnvFrom,
		}
		if w.Resources != nil {
			container.Resources = *w.Resources
		}
		deploy.Spec.Template = corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: w.Labels},
			Spec: corev1.PodSpec{
				ServiceAccountName:           w.ServiceAccount,
				AutomountServiceAccountToken: &automount,
				Containers:                   []corev1.Container{container},
			},
		}
		return controllerutil.SetControllerReference(w.Owner, deploy, scheme)
	})
	return deploy, wrapErr("apply the adapter workload", err)
}

// Service describes the inbound Service for an adapter that declares
// spec.port. Both adapter kinds render it identically — the Service shares the
// Deployment's name and selector, so a ported adapter is reachable in-cluster
// at <workload-name>:<port> with nothing chart-side.
type Service struct {
	Owner       client.Object // the adapter CR (ownerRef → GC + ownership check)
	Name        string        // same as the Deployment name
	Labels      map[string]string
	SelectorKey string
	Port        *int32 // nil = no inbound surface
}

// EnsureService renders the adapter's inbound Service when spec.port is
// declared, and removes a previously reconciler-owned one when it is not.
//
// Removal is ownership-gated: a Service this reconciler does not control (a
// hand-made one under the same name) is left alone rather than deleted.
func EnsureService(ctx context.Context, c client.Client, scheme *runtime.Scheme, s Service) error {
	if s.Port == nil {
		var svc corev1.Service
		err := c.Get(ctx, types.NamespacedName{Namespace: s.Owner.GetNamespace(), Name: s.Name}, &svc)
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the adapter service: %w", err)
		}
		if metav1.IsControlledBy(&svc, s.Owner) {
			return wrapErr("delete the adapter service", client.IgnoreNotFound(c.Delete(ctx, &svc)))
		}
		return nil
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: s.Name, Namespace: s.Owner.GetNamespace()}}
	_, err := controllerutil.CreateOrUpdate(ctx, c, svc, func() error {
		svc.Labels = s.Labels
		svc.Spec.Selector = map[string]string{s.SelectorKey: s.Owner.GetName()}
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       *s.Port,
			TargetPort: intstr.FromInt32(*s.Port),
		}}
		return controllerutil.SetControllerReference(s.Owner, svc, scheme)
	})
	return wrapErr("apply the adapter service", err)
}

// wrapErr adds what was being done to an error, and leaves nil alone.
func wrapErr(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
