package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// StatePutCommand writes an adapter cursor value
// (PUT /channel/state/{channel}/{key}). The payload is the business data; the
// processor derives the meta and the binding owns the wire shape.
type StatePutCommand struct {
	Channel string
	Key     string
	Value   string
}

// ensureCommands builds the processors once, lazily, and registers every
// handler. Sync commands run with no transport; the fluent Plug binds the
// Transport to the conversation lane (a library constant, never a raw queue
// string in usage code).
func (s *Server) ensureCommands() {
	s.commandsOnce.Do(func() {
		// main wires the shared processor (plugged) and the reconcilers/sweeps
		// register on it too; a Server built without one (tests) constructs its
		// own here.
		if s.Commands == nil {
			s.Commands = command.NewProcessor(nil)
			command.Plug(s.Commands).Transport(s.Transport).Lane(command.QueueConversation).Apply()
		}
		if s.Queries == nil {
			s.Queries = query.NewProcessor()
		}
		s.registerStateCommands()
		s.registerStatusCommands()
		s.registerSignalCommands()
		s.registerActivityCommands()
		s.registerReadCommands()
		s.registerOpsCommands()
		s.registerWorkDoneCommands()
		s.registerContextReportCommands()
		s.registerStateQueries()
		s.registerListQueries()
		s.registerTaskQueries()
		s.registerChannelQueries()
		s.registerPipelineQueries()
		s.registerCoordinateQueries()
	})
}

func (s *Server) registerStateCommands() {
	_ = command.Register(s.Commands, s.putChannelState)
}

// putChannelState is pure business logic over its payload; its I/O uses
// context.Background() because a pure handler has no ctx to propagate.
func (s *Server) putChannelState(c StatePutCommand) (okReply, error) {
	key := state.AdapterStateKey(state.SurfaceChannel, c.Channel, c.Key)
	if err := putAdapterState(context.Background(), s.AdapterState, key, c.Value); err != nil {
		return okReply{}, err
	}
	return acknowledgement(), nil
}

// StateGetQuery reads a channel's adapter cursor value
// (GET /channel/state/{channel}/{key}).
type StateGetQuery struct {
	Channel string
	Key     string
}

// SignalStateGetQuery reads a signal source's adapter cursor value
// (GET /signal/state/{source}/{key}).
type SignalStateGetQuery struct {
	Source string
	Key    string
}

// ConversationGetQuery reads one conversation record with its runs
// (GET /state/conversations/{name}).
type ConversationGetQuery struct {
	Name string
}

// adapterStateValue is an adapter cursor read, wrapped as {"value":...}.
type adapterStateValue struct {
	Value string `json:"value"`
}

func (s *Server) registerStateQueries() {
	_ = query.Register(s.Queries, s.getChannelState)
	_ = query.Register(s.Queries, s.getSignalState)
	_ = query.Register(s.Queries, s.getConversation)
}

func (s *Server) getChannelState(q StateGetQuery) (adapterStateValue, error) {
	return s.readAdapterState(state.AdapterStateKey(state.SurfaceChannel, q.Channel, q.Key))
}

func (s *Server) getSignalState(q SignalStateGetQuery) (adapterStateValue, error) {
	return s.readAdapterState(state.AdapterStateKey(state.SurfaceSignalSource, q.Source, q.Key))
}

func (s *Server) readAdapterState(key state.Key) (adapterStateValue, error) {
	v, err := getAdapterState(context.Background(), s.AdapterState, key)
	return adapterStateValue{Value: v}, err
}

func (s *Server) getConversation(q ConversationGetQuery) (conversationWire, error) {
	rec, rev, runs, err := s.Runs.GetWithItems(context.Background(), state.Key(q.Name))
	if errors.Is(err, state.ErrNotFound) {
		return conversationWire{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
	}
	if err != nil {
		return conversationWire{}, err
	}
	return newConversationWire(&rec, rev, runs), nil
}

// decodeChannel resolves and scopes a channel for a binding's decode step.
func (s *Server) decodeChannel(r *http.Request, name string) (string, error) {
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
		return "", &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown channel %q", name)}
	}
	if !scopeAllows(r, ch.Spec.Adapter) {
		return "", &cqrs.Error{Code: cqrs.CodeForbidden, Detail: errScopeOtherAdapter}
	}
	return ch.Name, nil
}

// decodeAdapterStateValue reads a cursor write's body, bounded to the value
// limit as the original body cap was: an over-long body truncates and fails
// to parse, refused as unreadable JSON.
func decodeAdapterStateValue(r *http.Request) (string, error) {
	r.Body = io.NopCloser(io.LimitReader(r.Body, maxAdapterStateValueBytes))
	in, err := httptransport.DecodeJSON[adapterStateValue](r)
	if err != nil {
		return "", errors.New(errInvalidJSON)
	}
	return in.Value, nil
}

func (s *Server) decodeStatePut(r *http.Request) (StatePutCommand, error) {
	name, err := s.decodeChannel(r, r.PathValue(pathChannel))
	if err != nil {
		return StatePutCommand{}, err
	}
	value, err := decodeAdapterStateValue(r)
	if err != nil {
		return StatePutCommand{}, err
	}
	return StatePutCommand{Channel: name, Key: r.PathValue(pathKey), Value: value}, nil
}

func (s *Server) decodeStateConversationGet(r *http.Request) (ConversationGetQuery, error) {
	for k := range r.URL.Query() {
		return ConversationGetQuery{}, fmt.Errorf("unknown query parameter %q", k)
	}
	return ConversationGetQuery{Name: r.PathValue(pathName)}, nil
}

func (s *Server) decodeStateGet(r *http.Request) (StateGetQuery, error) {
	name, err := s.decodeChannel(r, r.PathValue(pathChannel))
	if err != nil {
		return StateGetQuery{}, err
	}
	return StateGetQuery{Channel: name, Key: r.PathValue(pathKey)}, nil
}

func (s *Server) decodeSignalStateGet(r *http.Request) (SignalStateGetQuery, error) {
	name, err := s.decodeSignalSource(r, r.PathValue(pathSource))
	if err != nil {
		return SignalStateGetQuery{}, err
	}
	return SignalStateGetQuery{Source: name, Key: r.PathValue(pathKey)}, nil
}
