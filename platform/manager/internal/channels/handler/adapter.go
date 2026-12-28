package handler

import (
	"context"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
)

// AdapterDeploymentName names the handler-owned workload of an adopter's
// ChannelAdapter CR. The console is the one exception (domain.AdapterWorkloadName).
func AdapterDeploymentName(adapterName string) string {
	return domain.AdapterWorkloadName(adapterName, nil)
}

const channelAdapterLabelKey = "agentops.dev/adapter"

// Adapters owns channel-adapter workloads: one Deployment (+ Service when a
// port is declared) per ChannelAdapter, with the contract URL, a derived
// per-adapter token, and every served Channel's projected credentials. The
// adapter CR's NAME is the routing key — Channels select it via spec.adapter,
// so one adapter per implementation holds by construction.
type Adapters struct {
	Client client.Client
	Scheme *runtime.Scheme
	// ManagerURL is injected as MANAGER_URL (the adapter contract endpoint).
	ManagerURL string
	// MasterToken derives per-adapter contract tokens; empty disables auth
	// injection (the adapter surface is then 503 manager-side anyway).
	MasterToken string
	// FloorServiceAccount is the release's floor account, from bootstrap
	// configuration. An adapter naming none runs as it — bound to nothing, and
	// refused as a binding target by the chart that renders it.
	FloorServiceAccount string
	// ConversationNamespace is injected as CONVERSATION_NAMESPACE, a literal
	// value beside POD_NAMESPACE (split-conversation-namespace). Equal to
	// POD_NAMESPACE in a single-namespace release. Every channel adapter gets
	// it, the same way every one gets POD_NAMESPACE — only the console reads
	// it today, but it is a protocol constant the handler injects, not CR
	// configuration, so there is nothing adapter-specific to gate it on.
	ConversationNamespace string
	// IconSync fetches spec.icon when it names something to fetch. Nil in a
	// test building this handler without one — icon fetching is cosmetic.
	IconSync *iconsync.Syncer
	// Checks compiles an adapter's declared configSchema.
	Checks adapterkit.SchemaChecks
}

// Reconcile renders the adapter workload for one ChannelAdapter. Each step
// below is a single named call — the "why" behind any one of them lives on
// that step's own function, not here.
func (r *Adapters) Reconcile(ctx context.Context, c contract.ReconcileChannelAdapter) (contract.ReconcileResult, error) {
	var adapter agentopsv1alpha1.ChannelAdapter
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, &adapter); err != nil {
		return contract.ReconcileResult{}, wrapErr("read the ChannelAdapter", client.IgnoreNotFound(err))
	}

	served, err := r.projectServedChannelCredentials(ctx, &adapter)
	if err != nil {
		return contract.ReconcileResult{}, err
	}
	// Looked up every reconcile, never cached: absence must remove the second
	// identity, not leave a token behind in a pod nobody re-rendered.
	signalIdentity, err := r.servedSignalAdapter(ctx, &adapter)
	if err != nil {
		return contract.ReconcileResult{}, err
	}
	env := r.buildAdapterEnv(&adapter, signalIdentity)
	labels := buildAdapterLabels(&adapter)

	deploy, err := r.reconcileWorkload(ctx, &adapter, labels, env, served.envFrom)
	if err != nil {
		return contract.ReconcileResult{}, err
	}
	return contract.ReconcileResult{}, r.patchStatus(ctx, &adapter, served, deploy)
}

// servedChannels is what a ChannelAdapter's served Channels contribute to its
// workload: how many there are, their projected credentials, and the env
// prefixes that collided.
type servedChannels struct {
	count      int
	envFrom    []corev1.EnvFromSource
	collisions []string
}

// projectServedChannelCredentials counts the Channels served by this adapter
// (spec.adapter naming it) and projects their credentials into env-from
// sources, collisions reported but never blocking (first channel wins).
func (r *Adapters) projectServedChannelCredentials(ctx context.Context,
	adapter *agentopsv1alpha1.ChannelAdapter) (servedChannels, error) {

	var channels agentopsv1alpha1.ChannelList
	if err := r.Client.List(ctx, &channels, client.InNamespace(adapter.Namespace)); err != nil {
		return servedChannels{}, wrapErr("list the Channels", err)
	}
	served := servedChannels{}
	var creds []adapterkit.CredentialItem
	for i := range channels.Items {
		ch := &channels.Items[i]
		if ch.Spec.Adapter != adapter.Name {
			continue
		}
		served.count++
		if ch.Spec.CredentialsSecretRef != nil {
			creds = append(creds, adapterkit.CredentialItem{Name: ch.Name, SecretName: ch.Spec.CredentialsSecretRef.Name})
		}
	}
	served.envFrom, served.collisions = adapterkit.ProjectCredentials(creds)
	return served, nil
}

// buildAdapterEnv assembles the workload's env vars from already-resolved
// inputs — the contract endpoint, the derived per-adapter token, the second
// SignalAdapter identity (empty when none serves through this workload), and
// LISTEN_ADDR when a port is declared. Pure: no client calls.
//
// The two tokens (channel, signal) use distinct derivation contexts, and each
// surface validates only against its own CRD list, so the identities stay
// separate — a channel token is still a stranger to /signal/*, and vice
// versa.
func (r *Adapters) buildAdapterEnv(adapter *agentopsv1alpha1.ChannelAdapter, signalIdentity string) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: "MANAGER_URL", Value: r.ManagerURL},
		{Name: "ADAPTER_NAME", Value: adapter.Name},
		{Name: "CONVERSATION_NAMESPACE", Value: r.ConversationNamespace},
	}
	if r.MasterToken != "" {
		env = append(env, corev1.EnvVar{Name: "ADAPTER_TOKEN", Value: domain.DeriveAdapterToken(r.MasterToken, adapter.Name)})
	}
	if signalIdentity != "" && r.MasterToken != "" {
		env = append(env,
			corev1.EnvVar{Name: "SIGNAL_ADAPTER_NAME", Value: signalIdentity},
			corev1.EnvVar{Name: "SIGNAL_ADAPTER_TOKEN", Value: domain.DeriveSignalAdapterToken(r.MasterToken, signalIdentity)})
	}
	if adapter.Spec.Port != nil {
		env = append(env, corev1.EnvVar{Name: "LISTEN_ADDR", Value: fmt.Sprintf(":%d", *adapter.Spec.Port)})
	}
	return env
}

// buildAdapterLabels returns the label set shared by the Deployment, its pod
// template and the Service — one definition so all three stay in lock-step.
func buildAdapterLabels(adapter *agentopsv1alpha1.ChannelAdapter) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":     "agentops-adapter",
		"app.kubernetes.io/instance": adapter.Name,
		channelAdapterLabelKey:       adapter.Name,
	}
}

// reconcileWorkload ensures the Deployment and, when ported, the Service the
// adapter CR owns. Returns the Deployment so the caller can read its
// availability for the Ready condition.
func (r *Adapters) reconcileWorkload(ctx context.Context, adapter *agentopsv1alpha1.ChannelAdapter,
	labels map[string]string, env []corev1.EnvVar, envFrom []corev1.EnvFromSource) (*appsv1.Deployment, error) {

	workloadName := domain.AdapterWorkloadName(adapter.Name, adapter.Labels)
	deploy, err := adapterkit.EnsureWorkload(ctx, r.Client, r.Scheme, adapterkit.Workload{
		Owner:       adapter,
		Name:        workloadName,
		Labels:      labels,
		SelectorKey: channelAdapterLabelKey,
		Image:       adapter.Spec.Image,
		Env:         env,
		EnvFrom:     envFrom,
		Singleton:   adapter.Spec.Singleton == nil || *adapter.Spec.Singleton,
		Resources:   adapter.Spec.Resources,
		// identity only — the operator binds no RBAC to this SA, ever
		ServiceAccount: adapterkit.ResolveServiceAccount(adapter.Spec.ServiceAccountName, r.FloorServiceAccount),
	})
	if err != nil {
		return nil, err
	}
	if err := adapterkit.EnsureService(ctx, r.Client, r.Scheme, adapterkit.Service{
		Owner:       adapter,
		Name:        workloadName,
		Labels:      labels,
		SelectorKey: channelAdapterLabelKey,
		Port:        adapter.Spec.Port,
	}); err != nil {
		return nil, err
	}
	if err := r.retireLegacyWorkload(ctx, adapter, workloadName); err != nil {
		return nil, err
	}
	return deploy, nil
}

// retireLegacyWorkload removes the pre-rename Deployment and Service a console
// ChannelAdapter used to own under agentops-adapter-<name>, so upgrading to the
// fixed agentops-console-backend name leaves no orphan behind. It acts only
// when the workload name actually changed, and only on objects this adapter
// owns — a stranger's same-named object is never touched.
func (r *Adapters) retireLegacyWorkload(ctx context.Context, adapter *agentopsv1alpha1.ChannelAdapter, workloadName string) error {
	legacyName := domain.AdapterWorkloadPrefix + adapter.Name
	if legacyName == workloadName {
		return nil
	}
	if err := r.deleteOwned(ctx, adapter, &appsv1.Deployment{}, legacyName); err != nil {
		return err
	}
	return r.deleteOwned(ctx, adapter, &corev1.Service{}, legacyName)
}

// deleteOwned deletes one object by name only when this adapter controls it.
// Absence is success — the upgrade may have already cleaned it up by hand.
func (r *Adapters) deleteOwned(ctx context.Context, adapter *agentopsv1alpha1.ChannelAdapter, obj client.Object, name string) error {
	key := types.NamespacedName{Namespace: adapter.Namespace, Name: name}
	if err := r.Client.Get(ctx, key, obj); err != nil {
		return wrapErr("read the legacy workload", client.IgnoreNotFound(err))
	}
	if !metav1.IsControlledBy(obj, adapter) {
		return nil
	}
	if err := r.Client.Delete(ctx, obj); err != nil {
		return wrapErr("retire the legacy workload", client.IgnoreNotFound(err))
	}
	return nil
}

// patchStatus compiles the declared schema, sets the Deployed and Ready
// conditions and persists the status subresource. The schema is
// compile-checked here, where it was authored — a broken one is reported but
// never blocks the workload.
func (r *Adapters) patchStatus(ctx context.Context,
	adapter *agentopsv1alpha1.ChannelAdapter, served servedChannels, deploy *appsv1.Deployment) error {

	schemaCond := adapterkit.DeclaredSchemaCondition(adapter.Spec.ConfigSchema, r.Checks)
	patch := client.MergeFrom(adapter.DeepCopy())
	adapterkit.ApplySchemaCondition(&adapter.Status.Conditions, schemaCond)
	adapter.Status.ServedChannels = int32(served.count) //nolint:gosec // a count of channels in one namespace

	if len(served.collisions) > 0 {
		log.FromContext(ctx).Info("credential projection collision", "adapter", adapter.Name, "collisions", served.collisions)
	}
	apimeta.SetStatusCondition(&adapter.Status.Conditions, buildDeployedCondition(served.collisions))
	apimeta.SetStatusCondition(&adapter.Status.Conditions, buildReadyCondition(deploy, served.count))
	iconsync.Apply(&adapter.Status.Conditions, r.IconSync.Sync(ctx, adapter.Spec.Icon))
	return wrapErr("patch the ChannelAdapter status", r.Client.Status().Patch(ctx, adapter, patch))
}

// buildDeployedCondition reports the workload as rendered, downgrading only
// the message — never the status — when credential projection collided; a
// collision is reported, not blocking (first channel wins).
func buildDeployedCondition(collisions []string) metav1.Condition {
	cond := metav1.Condition{Type: adapterkit.ConditionDeployed, Status: metav1.ConditionTrue, Reason: "WorkloadRendered"}
	if len(collisions) > 0 {
		cond.Reason = "CredentialCollision"
		cond.Message = "credential env prefixes collide after sanitization (first channel wins): " + strings.Join(collisions, "; ")
	}
	return cond
}

// buildReadyCondition reports Ready once the Deployment has at least one
// available replica.
func buildReadyCondition(deploy *appsv1.Deployment, served int) metav1.Condition {
	cond := metav1.Condition{Type: adapterkit.ConditionReady, Status: metav1.ConditionFalse, Reason: "WorkloadUnavailable"}
	if deploy.Status.AvailableReplicas > 0 {
		cond.Status = metav1.ConditionTrue
		cond.Reason = "WorkloadAvailable"
		cond.Message = fmt.Sprintf("serving %d channel(s)", served)
	}
	return cond
}

// servedSignalAdapter finds the SignalAdapter (if any) that names this
// ChannelAdapter in spec.servedBy. Deterministic when several do — the oldest,
// name-tiebroken — because a pod gets ONE signal identity: a second would be a
// token the process has no way to choose between.
func (r *Adapters) servedSignalAdapter(ctx context.Context,
	adapter *agentopsv1alpha1.ChannelAdapter) (string, error) {

	var list agentopsv1alpha1.SignalAdapterList
	if err := r.Client.List(ctx, &list, client.InNamespace(adapter.Namespace)); err != nil {
		return "", wrapErr("list the SignalAdapters", err)
	}
	best := ""
	var bestCreated metav1.Time
	for i := range list.Items {
		sa := &list.Items[i]
		if sa.Spec.ServedBy == nil || sa.Spec.ServedBy.Name != adapter.Name {
			continue
		}
		if best == "" || sa.CreationTimestamp.Before(&bestCreated) ||
			(sa.CreationTimestamp.Equal(&bestCreated) && sa.Name < best) {
			best, bestCreated = sa.Name, sa.CreationTimestamp
		}
	}
	return best, nil
}

// wrapErr adds what was being done to an error, and leaves nil alone.
func wrapErr(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
