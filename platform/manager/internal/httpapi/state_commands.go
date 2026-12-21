package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"io"
	"net/http"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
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
	// The handler is pure business logic closing over its dependency. It
	// receives the payload only; its I/O uses context.Background().
	_ = command.Register(s.Commands, func(c StatePutCommand) (bool, error) {
		key := state.AdapterStateKey(state.SurfaceChannel, c.Channel, c.Key)
		if err := putAdapterState(context.Background(), s.AdapterState, key, c.Value); err != nil {
			return false, err
		}
		return true, nil
	})
}

// statePutBinding is the PUT /channel/state binding: decode validates the
// channel and reads the body, the processor runs the handler, encode writes
// the recorded {"ok":true} shape. Refusals map to the recorded statuses.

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

func (s *Server) registerStateQueries() {
	_ = query.Register(s.Queries, func(q StateGetQuery) (string, error) {
		key := state.AdapterStateKey(state.SurfaceChannel, q.Channel, q.Key)
		return getAdapterState(context.Background(), s.AdapterState, key)
	})
	_ = query.Register(s.Queries, func(q SignalStateGetQuery) (string, error) {
		key := state.AdapterStateKey(state.SurfaceSignalSource, q.Source, q.Key)
		return getAdapterState(context.Background(), s.AdapterState, key)
	})
	_ = query.Register(s.Queries, func(q ConversationGetQuery) (conversationWire, error) {
		rec, rev, runs, err := s.Runs.GetWithItems(context.Background(), state.Key(q.Name))
		if err != nil {
			if errors.Is(err, state.ErrNotFound) {
				return conversationWire{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
			}
			return conversationWire{}, err
		}
		return newConversationWire(&rec, rev, runs), nil
	})
}

// ConversationGetQuery reads one conversation record with its runs
// (GET /state/conversations/{name}).
type ConversationGetQuery struct {
	Name string
}

// decodeChannel resolves and scopes a channel for a binding's decode step.
func (s *Server) decodeChannel(r *http.Request, name string) (string, error) {
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
		return "", &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown channel %q", name)}
	}
	if !scopeAllows(r, ch.Spec.Adapter) {
		return "", &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
	}
	return ch.Name, nil
}

func (s *Server) decodeStatePut(r *http.Request) (StatePutCommand, error) {
	name := r.PathValue(pathChannel)
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
		return StatePutCommand{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown channel %q", name)}
	}
	if !scopeAllows(r, ch.Spec.Adapter) {
		return StatePutCommand{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<10))
	var in struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return StatePutCommand{}, errors.New(errInvalidJSON)
	}
	return StatePutCommand{Channel: ch.Name, Key: r.PathValue(pathKey), Value: in.Value}, nil
}

func (s *Server) encodeStatePut(w http.ResponseWriter, ok bool) {
	httptransport.WriteJSON(w, 200, map[string]bool{fieldOK: ok})
}

func (s *Server) decodeStateConversationGet(r *http.Request) (ConversationGetQuery, error) {
	for k := range r.URL.Query() {
		return ConversationGetQuery{}, fmt.Errorf("unknown query parameter %q", k)
	}
	return ConversationGetQuery{Name: r.PathValue(pathName)}, nil
}

func (s *Server) encodeStateConversationGet(w http.ResponseWriter, resp cqrs.QueryResponse[conversationWire]) {
	httptransport.WriteJSON(w, 200, resp.Data)
}

func (s *Server) decodeStateGet(r *http.Request) (StateGetQuery, error) {
	name, err := s.decodeChannel(r, r.PathValue(pathChannel))
	if err != nil {
		return StateGetQuery{}, err
	}
	return StateGetQuery{Channel: name, Key: r.PathValue(pathKey)}, nil
}

func (s *Server) encodeStateGet(w http.ResponseWriter, resp cqrs.QueryResponse[string]) {
	httptransport.WriteJSON(w, 200, map[string]string{fieldValue: resp.Data})
}

func (s *Server) decodeSignalStateGet(r *http.Request) (SignalStateGetQuery, error) {
	name, err := s.decodeSignalSource(r, r.PathValue(pathSource))
	if err != nil {
		return SignalStateGetQuery{}, err
	}
	return SignalStateGetQuery{Source: name, Key: r.PathValue(pathKey)}, nil
}

func (s *Server) encodeSignalStateGet(w http.ResponseWriter, resp cqrs.QueryResponse[string]) {
	httptransport.WriteJSON(w, 200, map[string]string{fieldValue: resp.Data})
}
