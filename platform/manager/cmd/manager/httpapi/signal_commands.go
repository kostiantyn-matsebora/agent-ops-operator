package httpapi

import (
	"context"
	"fmt"
	"net/http"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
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
	Source string
	Report readyReport
}

func (s *Server) registerSignalCommands() {
	_ = command.Register(s.Commands, s.putSignalState)
	_ = command.Register(s.Commands, s.setSignalStatus)
}

func (s *Server) putSignalState(c SignalStatePutCommand) (okReply, error) {
	key := state.AdapterStateKey(state.SurfaceSignalSource, c.Source, c.Key)
	if err := putAdapterState(context.Background(), s.AdapterState, key, c.Value); err != nil {
		return okReply{}, err
	}
	return acknowledgement(), nil
}

func (s *Server) setSignalStatus(c SignalStatusCommand) (okReply, error) {
	ctx := context.Background()
	var src agentopsv1alpha1.SignalSource
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: c.Source}, &src); err != nil {
		return okReply{}, fmt.Errorf("get signal source %s: %w", c.Source, err)
	}
	if err := s.reportReady(ctx, &src, &src.Status.Conditions, c.Report); err != nil {
		return okReply{}, err
	}
	return acknowledgement(), nil
}

// decodeSignalSource resolves and scopes a signal source for a binding's
// decode step, returning the recorded refusals as cqrs errors.
func (s *Server) decodeSignalSource(r *http.Request, name string) (string, error) {
	var src agentopsv1alpha1.SignalSource
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &src); err != nil {
		return "", &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown signal source %q", name)}
	}
	if !scopeAllows(r, src.Spec.Adapter) {
		return "", &cqrs.Error{Code: cqrs.CodeForbidden, Detail: errScopeOtherAdapter}
	}
	return src.Name, nil
}

func (s *Server) decodeSignalStatePut(r *http.Request) (SignalStatePutCommand, error) {
	name, err := s.decodeSignalSource(r, r.PathValue(pathSource))
	if err != nil {
		return SignalStatePutCommand{}, err
	}
	value, err := decodeAdapterStateValue(r)
	if err != nil {
		return SignalStatePutCommand{}, err
	}
	return SignalStatePutCommand{Source: name, Key: r.PathValue(pathKey), Value: value}, nil
}

func (s *Server) decodeSignalStatus(r *http.Request) (SignalStatusCommand, error) {
	name, err := s.decodeSignalSource(r, r.PathValue(pathName))
	if err != nil {
		return SignalStatusCommand{}, err
	}
	rep, err := decodeReadyReport(r)
	if err != nil {
		return SignalStatusCommand{}, err
	}
	return SignalStatusCommand{Source: name, Report: rep}, nil
}
