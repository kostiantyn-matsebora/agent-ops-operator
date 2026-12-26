package handler

import (
	"context"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
)

const signalAdapterLabelKey = "agentops.dev/signal-adapter"

// Adapters owns signal-adapter workloads — the SignalAdapter sibling of the
// channel adapter reconciler, on the shared workload machinery: per-adapter
// derived token (signal derivation context), ADAPTER_NAME env, and credential
// projection from served SignalSources. The adapter CR's NAME is the routing
// key — SignalSources select it via spec.adapter. When spec.port is declared
// the handler also owns a Service agentops-signal-<name> and injects
// LISTEN_ADDR, so enabling a webhook-receiving adapter is a complete appliance
// with no chart-side connectivity.
type Adapters struct {
	Client client.Client
	Scheme *runtime.Scheme
	// ManagerURL is injected as MANAGER_URL (the signal contract endpoint).
	ManagerURL string
	// MasterToken derives per-adapter contract tokens; empty disables auth
	// injection (the signal surface is then 503 manager-side anyway).
	MasterToken string
	// DeriveToken derives one adapter's contract token from the master token.
	// The derivation is the channels side's; the handler is handed it.
	DeriveToken func(master, adapter string) string
	// FloorServiceAccount is the release's floor account, from bootstrap
	// configuration. An adapter naming none runs as it — bound to nothing, and
	// refused as a binding target by the chart that renders it.
	FloorServiceAccount string
	// ConversationNamespace is injected as CONVERSATION_NAMESPACE, a literal
	// value beside POD_NAMESPACE — equal to it in a single-namespace release.
	ConversationNamespace string
	// IconSync fetches spec.icon when it names something to fetch. Nil in a
	// test building this handler without one — icon fetching is cosmetic.
	IconSync *iconsync.Syncer
	// Checks compiles an adapter's declared configSchema.
	Checks adapterkit.SchemaChecks
}

// Reconcile renders the adapter workload for one SignalAdapter.
func (h *Adapters) Reconcile(ctx context.Context, c contract.ReconcileSignalAdapter) (contract.ReconcileResult, error) {
	var adapter agentopsv1alpha1.SignalAdapter
	if err := h.Client.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, &adapter); err != nil {
		return contract.ReconcileResult{}, wrapErr("read the SignalAdapter", client.IgnoreNotFound(err))
	}

	served, creds, err := h.servedSources(ctx, &adapter)
	if err != nil {
		return contract.ReconcileResult{}, err
	}
	envFrom, collisions := adapterkit.ProjectCredentials(creds)

	// Externally served: this identity lives in ANOTHER adapter's pod, so this
	// handler owns no workload at all. Returning before the workload is
	// ensured is the whole mechanism — there is no "empty deployment" to
	// garbage-collect, because none was ever rendered.
	if adapter.Spec.ServedBy != nil {
		return contract.ReconcileResult{}, h.reconcileExternallyServed(ctx, &adapter, served)
	}

	deploy, err := h.ensureWorkload(ctx, &adapter, envFrom)
	if err != nil {
		return contract.ReconcileResult{}, err
	}
	return contract.ReconcileResult{}, h.patchStatus(ctx, &adapter, deploy, served, collisions)
}

// ensureWorkload renders the adapter's Deployment and Service.
func (h *Adapters) ensureWorkload(ctx context.Context, adapter *agentopsv1alpha1.SignalAdapter, envFrom []corev1.EnvFromSource) (*appsv1.Deployment, error) {
	labels := map[string]string{
		"app.kubernetes.io/name":     "agentops-signal-adapter",
		"app.kubernetes.io/instance": adapter.Name,
		signalAdapterLabelKey:        adapter.Name,
	}
	name := domain.AdapterWorkloadName(adapter.Name)
	deploy, err := adapterkit.EnsureWorkload(ctx, h.Client, h.Scheme, adapterkit.Workload{
		Owner:          adapter,
		Name:           name,
		Labels:         labels,
		SelectorKey:    signalAdapterLabelKey,
		Image:          adapter.Spec.Image,
		Env:            h.adapterEnv(adapter),
		EnvFrom:        envFrom,
		Singleton:      adapter.Spec.Singleton == nil || *adapter.Spec.Singleton,
		Resources:      adapter.Spec.Resources,
		ServiceAccount: adapterkit.ResolveServiceAccount(adapter.Spec.ServiceAccountName, h.FloorServiceAccount),
	})
	if err != nil {
		return nil, err
	}
	if svcErr := adapterkit.EnsureService(ctx, h.Client, h.Scheme, adapterkit.Service{
		Owner:       adapter,
		Name:        name,
		Labels:      labels,
		SelectorKey: signalAdapterLabelKey,
		Port:        adapter.Spec.Port,
	}); svcErr != nil {
		return nil, svcErr
	}
	return deploy, nil
}

// patchStatus writes the Deployed, Ready and schema conditions. The declared
// schema is compile-checked here, where it was authored — a broken one is
// reported but never blocks the workload.
func (h *Adapters) patchStatus(ctx context.Context, adapter *agentopsv1alpha1.SignalAdapter, deploy *appsv1.Deployment, served int, collisions []string) error {
	schemaCond := adapterkit.DeclaredSchemaCondition(adapter.Spec.ConfigSchema, h.Checks)
	patch := client.MergeFrom(adapter.DeepCopy())
	adapterkit.ApplySchemaCondition(&adapter.Status.Conditions, schemaCond)
	adapter.Status.ServedSources = int32(served) //nolint:gosec // a count of sources in one namespace
	deployed := metav1.Condition{Type: adapterkit.ConditionDeployed, Status: metav1.ConditionTrue, Reason: "WorkloadRendered"}
	if len(collisions) > 0 {
		deployed.Reason = "CredentialCollision"
		deployed.Message = "credential env prefixes collide after sanitization (first source wins): " + strings.Join(collisions, "; ")
		log.FromContext(ctx).Info("credential projection collision", "adapter", adapter.Name, "collisions", collisions)
	}
	apimeta.SetStatusCondition(&adapter.Status.Conditions, deployed)
	ready := metav1.Condition{Type: adapterkit.ConditionReady, Status: metav1.ConditionFalse, Reason: "WorkloadUnavailable"}
	if deploy.Status.AvailableReplicas > 0 {
		ready.Status = metav1.ConditionTrue
		ready.Reason = "WorkloadAvailable"
		ready.Message = fmt.Sprintf("serving %d source(s)", served)
	}
	apimeta.SetStatusCondition(&adapter.Status.Conditions, ready)
	iconsync.Apply(&adapter.Status.Conditions, h.IconSync.Sync(ctx, adapter.Spec.Icon))
	if err := h.Client.Status().Patch(ctx, adapter, patch); err != nil {
		return fmt.Errorf("patch status of signal adapter %s: %w", adapter.Name, err)
	}
	return nil
}

// servedSources counts the sources naming this adapter and collects their
// credential Secrets for projection.
func (h *Adapters) servedSources(ctx context.Context, adapter *agentopsv1alpha1.SignalAdapter) (int, []adapterkit.CredentialItem, error) {
	var sources agentopsv1alpha1.SignalSourceList
	if err := h.Client.List(ctx, &sources, client.InNamespace(adapter.Namespace)); err != nil {
		return 0, nil, fmt.Errorf("list signal sources for adapter %s: %w", adapter.Name, err)
	}
	served := 0
	var creds []adapterkit.CredentialItem
	for i := range sources.Items {
		src := &sources.Items[i]
		if src.Spec.Adapter != adapter.Name {
			continue
		}
		served++
		if src.Spec.CredentialsSecretRef != nil {
			creds = append(creds, adapterkit.CredentialItem{Name: src.Name, SecretName: src.Spec.CredentialsSecretRef.Name})
		}
	}
	return served, creds, nil
}

// adapterEnv is the env the handler injects into the adapter workload.
func (h *Adapters) adapterEnv(adapter *agentopsv1alpha1.SignalAdapter) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: "MANAGER_URL", Value: h.ManagerURL},
		{Name: "ADAPTER_NAME", Value: adapter.Name},
		// A literal value, never a downward-API field like POD_NAMESPACE
		// beside it: it names a DIFFERENT namespace than the pod runs in.
		{Name: "CONVERSATION_NAMESPACE", Value: h.ConversationNamespace},
	}
	if h.MasterToken != "" {
		env = append(env, corev1.EnvVar{Name: "ADAPTER_TOKEN", Value: h.DeriveToken(h.MasterToken, adapter.Name)})
	}
	if adapter.Spec.Port != nil {
		env = append(env, corev1.EnvVar{Name: "LISTEN_ADDR", Value: fmt.Sprintf(":%d", *adapter.Spec.Port)})
	}
	return env
}

// reconcileExternallyServed writes status for an adapter whose process belongs
// to another workload. Nothing is created: no Deployment, no Service, no
// ServiceAccount — the point of the mode is that two identities cost one pod.
//
// A dangling servedBy is reported rather than ignored: an adapter naming a
// workload that does not exist would otherwise sit silently Ready while nothing
// holds its token, and its sources would look Served while nothing serves them.
func (h *Adapters) reconcileExternallyServed(ctx context.Context, adapter *agentopsv1alpha1.SignalAdapter, served int) error {
	target := adapter.Spec.ServedBy
	// Switching an adapter INTO this mode must take its old workload away.
	// OwnerRef GC will not: the owner is still there, so a Deployment left from
	// the image mode would keep running — and "two identities, two pods" is
	// precisely what the mode exists to prevent.
	if err := h.removeOwnedWorkload(ctx, adapter); err != nil {
		return err
	}
	patch := client.MergeFrom(adapter.DeepCopy())
	adapterkit.ApplySchemaCondition(&adapter.Status.Conditions, adapterkit.DeclaredSchemaCondition(adapter.Spec.ConfigSchema, h.Checks))
	adapter.Status.ServedSources = int32(served) //nolint:gosec // a count of sources in one namespace

	apimeta.SetStatusCondition(&adapter.Status.Conditions, metav1.Condition{
		Type: adapterkit.ConditionDeployed, Status: metav1.ConditionTrue, Reason: adapterkit.ReasonServedBy,
		Message: fmt.Sprintf("no workload of its own: %s/%s serves this identity", target.Kind, target.Name),
	})
	ready, err := h.servedByReady(ctx, adapter, served)
	if err != nil {
		return err
	}
	apimeta.SetStatusCondition(&adapter.Status.Conditions, ready)
	iconsync.Apply(&adapter.Status.Conditions, h.IconSync.Sync(ctx, adapter.Spec.Icon))
	return wrapErr("patch the SignalAdapter status", h.Client.Status().Patch(ctx, adapter, patch))
}

// servedByReady is the Ready condition of an externally served adapter: True
// while the workload it names exists.
func (h *Adapters) servedByReady(ctx context.Context, adapter *agentopsv1alpha1.SignalAdapter, served int) (metav1.Condition, error) {
	target := adapter.Spec.ServedBy
	ready := metav1.Condition{
		Type: adapterkit.ConditionReady, Status: metav1.ConditionTrue, Reason: adapterkit.ReasonServedBy,
		Message: fmt.Sprintf("served by %s/%s; %d source(s)", target.Kind, target.Name, served),
	}
	var host agentopsv1alpha1.ChannelAdapter
	if err := h.Client.Get(ctx, types.NamespacedName{Namespace: adapter.Namespace, Name: target.Name}, &host); err != nil {
		if !apierrors.IsNotFound(err) {
			return ready, fmt.Errorf("read the adapter workload: %w", err)
		}
		ready.Status = metav1.ConditionFalse
		ready.Reason = "ServingAdapterMissing"
		ready.Message = fmt.Sprintf("servedBy names %s/%s, which does not exist — nothing holds this adapter's token",
			target.Kind, target.Name)
	}
	return ready, nil
}

// removeOwnedWorkload deletes what this handler would otherwise own and what
// would keep RUNNING or ROUTING if left behind: the Deployment and the Service.
// Only ever called for an externally-served adapter, where the correct number of
// each is zero.
//
// The ServiceAccount is deliberately NOT deleted. The manager holds no `delete`
// verb on serviceaccounts — it creates them and lets ownerRef GC remove them
// when the adapter CR goes away — and widening that grant to tidy up an inert
// object would be the wrong trade: a leftover SA carries zero RBAC, no token
// automount and no workload, so it costs nothing, while a leftover Deployment is
// the second pod this whole mode exists to prevent.
func (h *Adapters) removeOwnedWorkload(ctx context.Context, adapter *agentopsv1alpha1.SignalAdapter) error {
	meta := metav1.ObjectMeta{Name: domain.AdapterWorkloadName(adapter.Name), Namespace: adapter.Namespace}
	for _, obj := range []client.Object{
		&appsv1.Deployment{ObjectMeta: meta},
		&corev1.Service{ObjectMeta: meta},
	} {
		if err := client.IgnoreNotFound(h.Client.Delete(ctx, obj)); err != nil {
			return fmt.Errorf("delete the adapter workload: %w", err)
		}
	}
	return nil
}

// wrapErr adds what was being done to an error, and leaves nil alone.
func wrapErr(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
