package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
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

// ensureCommands builds the command processor once, lazily. Sync commands run
// with no transport; async ones bind the Bus to the conversation lane. The
// queue is named here, at the transport boundary — never in a registration.
func (s *Server) ensureCommands() {
	s.commandsOnce.Do(func() {
		var t command.Transport
		if s.Bus != nil {
			t = command.Bind(s.Bus, "conv")
		}
		s.Commands = command.NewProcessor(t)
		s.Queries = query.NewProcessor()
		s.registerStateCommands()
		s.registerStatusCommands()
		s.registerSignalCommands()
		s.registerActivityCommands()
		s.registerReadCommands()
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
func (s *Server) statePutBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Sync(s.Commands,
		func(r *http.Request) (StatePutCommand, error) {
			name := r.PathValue("channel")
			var ch agentopsv1alpha1.Channel
			if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
				return StatePutCommand{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown channel %q", name)}
			}
			if !scopeAllows(r, ch.Spec.Adapter) {
				return StatePutCommand{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
			}
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1 << 10))
			var in struct {
				Value string `json:"value"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				return StatePutCommand{}, errors.New(errInvalidJSON)
			}
			return StatePutCommand{Channel: ch.Name, Key: r.PathValue("key"), Value: in.Value}, nil
		},
		func(w http.ResponseWriter, ok bool) { writeJSON(w, 200, map[string]bool{"ok": ok}) })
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

func (s *Server) stateConversationGetBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (ConversationGetQuery, error) {
			for k := range r.URL.Query() {
				return ConversationGetQuery{}, fmt.Errorf("unknown query parameter %q", k)
			}
			return ConversationGetQuery{Name: r.PathValue("name")}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[conversationWire]) {
			writeJSON(w, 200, resp.Data)
		})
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

func (s *Server) stateGetBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (StateGetQuery, error) {
			name, err := s.decodeChannel(r, r.PathValue("channel"))
			if err != nil {
				return StateGetQuery{}, err
			}
			return StateGetQuery{Channel: name, Key: r.PathValue("key")}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[string]) {
			writeJSON(w, 200, map[string]string{"value": resp.Data})
		})
}

func (s *Server) signalStateGetBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (SignalStateGetQuery, error) {
			name, err := s.decodeSignalSource(r, r.PathValue("source"))
			if err != nil {
				return SignalStateGetQuery{}, err
			}
			return SignalStateGetQuery{Source: name, Key: r.PathValue("key")}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[string]) {
			writeJSON(w, 200, map[string]string{"value": resp.Data})
		})
}
