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
		s.registerStateCommands()
		s.registerStatusCommands()
		s.registerSignalCommands()
		s.registerActivityCommands()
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