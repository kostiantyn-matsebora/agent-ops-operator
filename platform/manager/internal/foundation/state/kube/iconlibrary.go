package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// iconConfigMapPrefix names every ConfigMap this backend creates for
// state.IconLibrary, so a namespace listing can tell an icon's cache entry
// from any other ConfigMap the release or an adopter created.
const iconConfigMapPrefix = "agentops-icon-"

// iconRefHexLen bounds the object name (prefix + hex) well under the
// apiserver's 253-character ceiling, and matches signalNameFromTask's own
// 32-hex convention (internal/httpapi/ingesttask.go) for a name derived
// from an opaque string rather than carried from it.
const iconRefHexLen = 32

// The ConfigMap's own data keys. Data is binary and its size varies by
// format, so it lives in BinaryData; ContentType, FetchedAt and the raw
// reference are short strings that read fine as plain Data.
const (
	iconDataKey        = "data"
	iconContentTypeKey = "contentType"
	iconFetchedAtKey   = "fetchedAt"
	iconReferenceKey   = "reference"
)

// iconObjectName derives a valid Kubernetes object name from an arbitrary
// reference string (a URL or a <set>:<name>, neither DNS-1123-safe) by
// hashing it — ten objects naming the same reference land on the same
// name, which is what makes one Put serve every one of them. The raw
// reference itself is kept in the object's own data (iconReferenceKey) for
// a reader that needs it back, never used for the lookup itself.
func iconObjectName(ref string) string {
	sum := sha256.Sum256([]byte(ref))
	return iconConfigMapPrefix + hex.EncodeToString(sum[:])[:iconRefHexLen]
}

// iconLibrary is the kube backend of state.IconLibrary: a fetched icon as a
// ConfigMap, one per distinct reference (entity-icons design D-11).
type iconLibrary struct {
	base
}

// OpenIconLibrary returns the state.IconLibrary capability, scoped to
// namespace.
func OpenIconLibrary(c client.WithWatch, namespace string, opts ...Option) state.IconLibrary {
	return &iconLibrary{base: newBase(c, namespace, newConfig(opts))}
}

// Put stores icon under ref, upserting: an existing object is overwritten in
// place, a missing one is created ("replacing any value already there").
func (s *iconLibrary) Put(ctx context.Context, ref state.Key, icon state.Icon) error {
	name := iconObjectName(string(ref))
	var cm corev1.ConfigMap
	err := s.client.Get(ctx, s.namespacedName(name), &cm)
	switch {
	case err == nil:
		applyIcon(&cm, string(ref), icon)
		if err := s.client.Update(ctx, &cm); err != nil {
			return fmt.Errorf("kube: update icon %q: %w", ref, err)
		}
		return nil
	case apierrors.IsNotFound(err):
		cm = corev1.ConfigMap{}
		cm.Name, cm.Namespace = name, s.namespace
		applyIcon(&cm, string(ref), icon)
		if err := s.client.Create(ctx, &cm); err != nil {
			return fmt.Errorf("kube: create icon %q: %w", ref, err)
		}
		return nil
	default:
		return fmt.Errorf("kube: get icon %q before put: %w", ref, err)
	}
}

// Get returns the icon stored under ref, or ErrNotFound.
func (s *iconLibrary) Get(ctx context.Context, ref state.Key) (state.Icon, error) {
	var cm corev1.ConfigMap
	if err := s.client.Get(ctx, s.namespacedName(iconObjectName(string(ref))), &cm); err != nil {
		if apierrors.IsNotFound(err) {
			return state.Icon{}, state.ErrNotFound
		}
		return state.Icon{}, fmt.Errorf("kube: get icon %q: %w", ref, err)
	}
	return toIcon(&cm)
}

func applyIcon(cm *corev1.ConfigMap, ref string, icon state.Icon) {
	cm.Data = map[string]string{
		iconContentTypeKey: icon.ContentType,
		iconFetchedAtKey:   icon.FetchedAt.UTC().Format(time.RFC3339Nano),
		iconReferenceKey:   ref,
	}
	cm.BinaryData = map[string][]byte{iconDataKey: icon.Data}
}

func toIcon(cm *corev1.ConfigMap) (state.Icon, error) {
	fetchedAt, err := time.Parse(time.RFC3339Nano, cm.Data[iconFetchedAtKey])
	if err != nil {
		return state.Icon{}, fmt.Errorf("kube: icon %q: parse fetchedAt: %w", cm.Name, err)
	}
	return state.Icon{
		ContentType: cm.Data[iconContentTypeKey],
		Data:        cm.BinaryData[iconDataKey],
		FetchedAt:   fetchedAt,
	}, nil
}

var _ state.IconLibrary = (*iconLibrary)(nil)
