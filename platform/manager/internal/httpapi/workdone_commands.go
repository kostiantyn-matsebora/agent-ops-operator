package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
)

func (s *Server) registerWorkDoneCommands() {
	// The handler is pure: the report payload in, success out. It calls the
	// domain logic with the processor's base context.
	_ = command.Register(s.Commands, func(d workDone) (bool, error) {
		if err := s.processWorkDone(context.Background(), d); err != nil {
			return false, err
		}
		return true, nil
	})
}

func (s *Server) workDoneBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Sync(s.Commands,
		func(r *http.Request) (workDone, error) {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1 << 20))
			var d workDone
			if err := json.Unmarshal(body, &d); err != nil {
				return workDone{}, errors.New(errInvalidJSON)
			}
			if err := validateReport(&d); err != nil {
				return workDone{}, err
			}
			return d, nil
		},
		func(w http.ResponseWriter, ok bool) { writeJSON(w, 200, map[string]bool{"ok": ok}) })
}