package kube

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// The mapping helpers a module's own layout needs (manager-modulith design
// D6): a module maps its kind onto the objects this backend stores, so the
// generic conversions are exported instead of copied.

// ObjectRefToRef reads a reference's name, "" for an absent one.
func ObjectRefToRef(r *agentopsv1alpha1.ObjectRef) state.Ref { return objectRefToRef(r) }

// RefToObjectRef is the inverse of ObjectRefToRef.
func RefToObjectRef(r state.Ref) *agentopsv1alpha1.ObjectRef { return refToObjectRef(r) }

// MetaTimeToTimePtr converts a stored instant to a UTC time, nil when absent.
func MetaTimeToTimePtr(t *metav1.Time) *time.Time { return metaTimeToTimePtr(t) }

// TimeToMetaTimePtr is the inverse of MetaTimeToTimePtr.
func TimeToMetaTimePtr(t *time.Time) *metav1.Time { return timeToMetaTimePtr(t) }

// ExpiresAtFromAnnotations reads the expiry annotation, nil when absent.
func ExpiresAtFromAnnotations(annotations map[string]string) *time.Time {
	return expiresAtFromAnnotations(annotations)
}

// SetExpiresAt writes or clears the expiry annotation.
func SetExpiresAt(meta *metav1.ObjectMeta, at *time.Time) { setExpiresAt(meta, at) }

// MapSlice maps every element of in through f; an empty list is nil.
func MapSlice[From, To any](in []From, f func(From) To) []To { return mapSlice(in, f) }
