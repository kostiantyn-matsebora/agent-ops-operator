package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

const (
	msgMissingName = "missing name"
	msgMissingKey  = "missing key"
	msgInvalidJSON = "invalid JSON"

	// maxWriteAttempts bounds createOrUpdate's read-modify-write retries.
	maxWriteAttempts = 5
)

// errBody is the {"error": detail} refusal shape every route answers with.
func errBody(detail string) map[string]string { return map[string]string{"error": detail} }

// ProbeHandler serves the ControlPlaneProbe round trip: create-or-update by
// name, read by name, 404 on an unknown name. ControlPlaneProbe is
// disposable scaffolding (see its own type doc comment in api/v1alpha1) —
// this handler exists to prove the surface works end to end, and is
// deleted or renamed, never grown in place, once a real first resident of
// /control-plane/* is proposed.
type ProbeHandler struct {
	// Writer performs Create/Update. The manager's own cached client is fine
	// here — writes always reach the API server regardless of cache state.
	Writer client.Writer
	// Reader answers every Get, strongly consistent. A handler's own write
	// must never be missed by a cache that has not caught up — the same
	// reason httpapi.Server keeps a separate APIReader (Reader) beside its
	// cached Client.
	Reader client.Reader
	// Namespace is the manager's own operating namespace — the same one
	// every other kind it owns is read and written in.
	Namespace string
}

// probeBody is the wire shape for both the PUT request and the GET
// response.
type probeBody struct {
	// Name is OPTIONAL on PUT — the route's {name} is authoritative — but
	// when present it MUST agree with it. A caller whose body claims a
	// different name than the route gets refused with nothing stored,
	// rather than either one being silently preferred over the other.
	Name string `json:"name,omitempty"`
	// Key is required: the CRD's own validation says so, and this handler
	// enforces it explicitly rather than depend on the cluster having that
	// validation installed (CRD YAML, not every test fixture, enforces it).
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

// Put creates or updates the named ControlPlaneProbe.
func (h *ProbeHandler) Put(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, errBody(msgMissingName))
		return
	}
	in, err := decodeProbeBody(r)
	if err != nil {
		httptransport.WriteJSON(w, http.StatusBadRequest, errBody(msgInvalidJSON))
		return
	}
	if in.Name != "" && in.Name != name {
		httptransport.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("body name %q does not match route name %q", in.Name, name),
		})
		return
	}
	if in.Key == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, errBody(msgMissingKey))
		return
	}
	if err = h.createOrUpdate(r.Context(), name, in.Key, in.Value); err != nil {
		httptransport.WriteJSON(w, http.StatusInternalServerError, errBody(err.Error()))
		return
	}
	httptransport.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// decodeProbeBody reads the PUT body. An empty body is the zero value — the
// probe's own convention, so a body-less PUT falls through to the missing-key
// refusal rather than a JSON error; a non-empty body must be valid JSON.
func decodeProbeBody(r *http.Request) (probeBody, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return probeBody{}, fmt.Errorf("read probe body: %w", err)
	}
	var in probeBody
	if len(bytes.TrimSpace(body)) == 0 {
		return in, nil
	}
	if err = json.Unmarshal(body, &in); err != nil {
		return in, fmt.Errorf("decode probe body: %w", err)
	}
	return in, nil
}

// createOrUpdate re-reads and retries its own read-modify-write cycle on a
// conflict, the same shape httpapi.Server's setPhaseUnlessClosed uses for an
// optimistically-locked update. Without this, two concurrent PUTs to a name
// that does not exist yet both see NotFound and both Create — the loser gets
// IsAlreadyExists — and two concurrent PUTs to an existing name both Get the
// same resourceVersion and the loser's Update gets IsConflict. Either would
// otherwise surface as a flat 500 for a request that, semantically, should
// have converged to the same end state.
func (h *ProbeHandler) createOrUpdate(ctx context.Context, name, key, value string) error {
	for range maxWriteAttempts {
		var existing agentopsv1alpha1.ControlPlaneProbe
		err := h.Reader.Get(ctx, types.NamespacedName{Namespace: h.Namespace, Name: name}, &existing)
		retry := false
		switch {
		case err == nil:
			existing.Spec.Key, existing.Spec.Value = key, value
			err = h.Writer.Update(ctx, &existing)
			retry = apierrors.IsConflict(err)
		case apierrors.IsNotFound(err):
			probe := &agentopsv1alpha1.ControlPlaneProbe{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: h.Namespace},
				Spec:       agentopsv1alpha1.ControlPlaneProbeSpec{Key: key, Value: value},
			}
			err = h.Writer.Create(ctx, probe)
			retry = apierrors.IsAlreadyExists(err)
		}
		if !retry {
			return err
		}
	}
	return fmt.Errorf("conflict writing probe %q", name)
}

// Get reads the named ControlPlaneProbe, 404 on an unknown name.
func (h *ProbeHandler) Get(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, errBody(msgMissingName))
		return
	}
	var probe agentopsv1alpha1.ControlPlaneProbe
	if err := h.Reader.Get(r.Context(), types.NamespacedName{Namespace: h.Namespace, Name: name}, &probe); err != nil {
		if apierrors.IsNotFound(err) {
			httptransport.WriteJSON(w, http.StatusNotFound, errBody(fmt.Sprintf("probe %q not found", name)))
			return
		}
		httptransport.WriteJSON(w, http.StatusInternalServerError, errBody(err.Error()))
		return
	}
	httptransport.WriteJSON(w, http.StatusOK, probeBody{Name: probe.Name, Key: probe.Spec.Key, Value: probe.Spec.Value})
}
