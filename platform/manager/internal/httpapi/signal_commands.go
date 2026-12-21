package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"io"
	"net/http"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// SignalStatePutCommand writes a signal source's adapter cursor value
// (PUT /signal/state/{source}/{key}).
type SignalStatePutCommand struct {
	Source string
	Key    string
	Value  string
}

// SignalStatusCommand sets a signal source's Ready condition
// (POST /signal/sources/{name}/status).
type SignalStatusCommand struct {
	Source  string
	Ready   bool
	Reason  string
	Message string
}

func (s *Server) registerSignalCommands() {
	_ = command.Register(s.Commands, func(c SignalStatePutCommand) (bool, error) {
		key := state.AdapterStateKey(state.SurfaceSignalSource, c.Source, c.Key)
		if err := putAdapterState(context.Background(), s.AdapterState, key, c.Value); err != nil {
			return false, err
		}
		return true, nil
	})
	_ = command.Register(s.Commands, func(c SignalStatusCommand) (bool, error) {
		var src agentopsv1alpha1.SignalSource
		if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: c.Source}, &src); err != nil {
			return false, err
		}
		cond := metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "AdapterReady"}
		if !c.Ready {
			cond.Status = metav1.ConditionFalse
			cond.Reason = "AdapterError"
		}
		if c.Reason != "" {
			cond.Reason = c.Reason
		}
		cond.Message = c.Message
		patch := client.MergeFrom(src.DeepCopy())
		apimeta.SetStatusCondition(&src.Status.Conditions, cond)
		if err := s.Client.Status().Patch(context.Background(), &src, patch); err != nil {
			return false, err
		}
		return true, nil
	})
}

// decodeSignalSource resolves and scopes a signal source for a binding's
// decode step, returning the recorded refusals as cqrs errors.
func (s *Server) decodeSignalSource(r *http.Request, name string) (string, error) {
	var src agentopsv1alpha1.SignalSource
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &src); err != nil {
		return "", &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown signal source %q", name)}
	}
	if !scopeAllows(r, src.Spec.Adapter) {
		return "", &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
	}
	return src.Name, nil
}

func (s *Server) decodeSignalStatePut(r *http.Request) (SignalStatePutCommand, error) {
	name, err := s.decodeSignalSource(r, r.PathValue(pathSource))
	if err != nil {
		return SignalStatePutCommand{}, err
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<10))
	var in struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return SignalStatePutCommand{}, errors.New("invalid JSON")
	}
	return SignalStatePutCommand{Source: name, Key: r.PathValue(pathKey), Value: in.Value}, nil
}

func (s *Server) encodeSignalStatePut(w http.ResponseWriter, ok bool) {
	httptransport.WriteJSON(w, 200, map[string]bool{fieldOK: ok})
}

func (s *Server) decodeSignalStatus(r *http.Request) (SignalStatusCommand, error) {
	name, err := s.decodeSignalSource(r, r.PathValue(pathName))
	if err != nil {
		return SignalStatusCommand{}, err
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var in struct {
		Ready   bool   `json:"ready"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message,omitempty"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return SignalStatusCommand{}, errors.New(errInvalidJSON)
	}
	return SignalStatusCommand{Source: name, Ready: in.Ready, Reason: in.Reason, Message: in.Message}, nil
}

func (s *Server) encodeSignalStatus(w http.ResponseWriter, ok bool) {
	httptransport.WriteJSON(w, 200, map[string]bool{fieldOK: ok})
}
