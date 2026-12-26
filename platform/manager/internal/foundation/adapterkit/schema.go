package adapterkit

import (
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// maxConditionMessage bounds a schema message recorded on a condition.
const maxConditionMessage = 1024

// SchemaChecks answers the two questions the schema conditions ask. The rule
// that compiles and applies a configSchema belongs to the wiring module, so
// the caller hands in whichever way it reaches it: a direct call, or the
// wiring module's query.
type SchemaChecks interface {
	// Compile returns nil when raw is a schema that compiles.
	Compile(raw []byte) error
	// Violations returns the one-line summary of how config violates the
	// schema raw declares, and whether it conforms.
	Violations(raw, config []byte) (summary string, conforms bool, err error)
}

// DeclaredSchemaCondition compiles an adapter CR's optional spec.configSchema
// and returns the SchemaValid condition to record, or nil when nothing is
// declared (absence means "nothing to check").
//
// A schema that does not compile is reported where it was authored and MUST
// NOT affect the workload — it only disables downstream config validation.
func DeclaredSchemaCondition(raw *runtime.RawExtension, checks SchemaChecks) *metav1.Condition {
	if raw == nil || len(raw.Raw) == 0 {
		return nil
	}
	if err := checks.Compile(raw.Raw); err != nil {
		return &metav1.Condition{
			Type: ConditionSchemaValid, Status: metav1.ConditionFalse, Reason: ReasonInvalidSchema,
			Message: truncate("configSchema does not compile: "+err.Error(), maxConditionMessage),
		}
	}
	return &metav1.Condition{
		Type: ConditionSchemaValid, Status: metav1.ConditionTrue, Reason: "SchemaCompiled",
		Message: "spec.configSchema compiles; served CRs are validated against it",
	}
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit-3] + "..."
}

// ApplySchemaCondition records (or clears) SchemaValid on an adapter CR's
// condition list.
func ApplySchemaCondition(conds *[]metav1.Condition, cond *metav1.Condition) {
	if cond == nil {
		apimeta.RemoveStatusCondition(conds, ConditionSchemaValid)
		return
	}
	apimeta.SetStatusCondition(conds, *cond)
}

// ValidateAgainstAdapter renders the advisory ConfigValid condition for one
// served CR, or nil when there is nothing to check (no adapter CR, no declared
// schema, or a schema that does not compile — absence means "no contract",
// never "unknown").
//
// Advisory by construction: callers record the condition and change nothing
// else, so a violation can never stop a channel being served or a signal being
// ingested. The adapter's own Ready report stays authoritative, because a
// CR-declared schema may drift from the running image.
func ValidateAgainstAdapter(declared, config *runtime.RawExtension, adapterName string, checks SchemaChecks) *metav1.Condition {
	cond := DeclaredSchemaCondition(declared, checks)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		return nil
	}
	var raw []byte
	if config != nil {
		raw = config.Raw
	}
	summary, conforms, err := checks.Violations(declared.Raw, raw)
	if err != nil {
		return nil
	}
	if conforms {
		return &metav1.Condition{
			Type: ConditionConfigValid, Status: metav1.ConditionTrue, Reason: ReasonSchemaValidated,
			Message: fmt.Sprintf("spec.config conforms to the schema declared by %q", adapterName),
		}
	}
	return &metav1.Condition{
		Type: ConditionConfigValid, Status: metav1.ConditionFalse, Reason: ReasonSchemaViolation,
		Message: truncate(fmt.Sprintf("spec.config violates the schema declared by %q: %s", adapterName, summary), maxConditionMessage),
	}
}

// ApplyConfigValid records or clears ConfigValid on a served CR.
func ApplyConfigValid(conds *[]metav1.Condition, cond *metav1.Condition) {
	if cond == nil {
		apimeta.RemoveStatusCondition(conds, ConditionConfigValid)
		return
	}
	apimeta.SetStatusCondition(conds, *cond)
}

// ConfigValidUnchanged reports whether ConfigValid already matches, including
// the "should be absent" case.
func ConfigValidUnchanged(conds []metav1.Condition, want *metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, ConditionConfigValid)
	if want == nil {
		return existing == nil
	}
	return existing != nil && existing.Status == want.Status &&
		existing.Reason == want.Reason && existing.Message == want.Message
}
