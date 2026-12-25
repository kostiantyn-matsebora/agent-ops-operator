package controller

import (
	"context"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/configschema"
)

// The adapter machinery both adapter kinds share lives in foundation/adapterkit.
// This file is the Channel side's view of it, until the channels module
// (manager-modulith section 7) takes it over: the names its reconcilers and
// the integration tier already use, each delegating.

// Adapter condition types, owned by adapterkit.
const (
	ConditionServed       = adapterkit.ConditionServed
	ConditionDeployed     = adapterkit.ConditionDeployed
	ConditionReady        = adapterkit.ConditionReady
	ReasonServedBy        = adapterkit.ReasonServedBy
	ConditionSchemaValid  = adapterkit.ConditionSchemaValid
	ReasonInvalidSchema   = adapterkit.ReasonInvalidSchema
	ConditionConfigValid  = adapterkit.ConditionConfigValid
	ReasonSchemaValidated = adapterkit.ReasonSchemaValidated
	ReasonSchemaViolation = adapterkit.ReasonSchemaViolation
)

// FloorServiceAccountEnv names the bootstrap variable carrying the release's
// FLOOR account (see adapterkit).
const FloorServiceAccountEnv = adapterkit.FloorServiceAccountEnv

// CredentialEnvPrefix is the deterministic env-name prefix of a credential
// Secret projected into an adapter pod (see adapterkit).
func CredentialEnvPrefix(name string) string { return adapterkit.CredentialEnvPrefix(name) }

type (
	adapterWorkload = adapterkit.Workload
	adapterService  = adapterkit.Service
	credentialItem  = adapterkit.CredentialItem
)

func ensureAdapterWorkload(ctx context.Context, c client.Client, scheme *runtime.Scheme, w adapterWorkload) (*appsv1.Deployment, error) {
	return adapterkit.EnsureWorkload(ctx, c, scheme, w)
}

func ensureAdapterService(ctx context.Context, c client.Client, scheme *runtime.Scheme, s adapterService) error {
	return adapterkit.EnsureService(ctx, c, scheme, s)
}

func projectCredentials(items []credentialItem) ([]corev1.EnvFromSource, []string) {
	return adapterkit.ProjectCredentials(items)
}

func resolveAdapterServiceAccount(declared, floor string) string {
	return adapterkit.ResolveServiceAccount(declared, floor)
}

// configschemaChecks answers adapterkit's schema questions with the wiring
// domain's own rule, called directly: this package is not a module.
type configschemaChecks struct{}

func (configschemaChecks) Compile(raw []byte) error {
	_, err := configschema.Compile(raw)
	return err
}

func (configschemaChecks) Violations(raw, config []byte) (string, bool, error) {
	schema, err := configschema.Compile(raw)
	if err != nil {
		return "", false, err
	}
	violations := configschema.Validate(schema, config)
	return configschema.Summarize(violations, 0), len(violations) == 0, nil
}

func declaredSchemaCondition(raw *runtime.RawExtension) *metav1.Condition {
	return adapterkit.DeclaredSchemaCondition(raw, configschemaChecks{})
}

func applySchemaCondition(conds *[]metav1.Condition, cond *metav1.Condition) {
	adapterkit.ApplySchemaCondition(conds, cond)
}

func validateAgainstAdapter(declared, config *runtime.RawExtension, adapterName string) *metav1.Condition {
	return adapterkit.ValidateAgainstAdapter(declared, config, adapterName, configschemaChecks{})
}

func applyConfigValid(conds *[]metav1.Condition, cond *metav1.Condition) {
	adapterkit.ApplyConfigValid(conds, cond)
}

func configValidUnchanged(conds []metav1.Condition, want *metav1.Condition) bool {
	return adapterkit.ConfigValidUnchanged(conds, want)
}

func releaseAdapterStateKeys(ctx context.Context, coll state.Collection[string], surface string, obj client.Object) {
	adapterkit.ReleaseAdapterStateKeys(ctx, coll, surface, obj)
}

func deleteOnlyPredicate() predicate.Funcs { return adapterkit.DeleteOnlyPredicate() }
