package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"io"
	"net/http"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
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

func (s *Server) decodeWorkDone(r *http.Request) (workDone, error) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var d workDone
	if err := json.Unmarshal(body, &d); err != nil {
		return workDone{}, errors.New(errInvalidJSON)
	}
	if err := validateReport(&d); err != nil {
		return workDone{}, err
	}
	return d, nil
}

func (s *Server) encodeWorkDone(w http.ResponseWriter, ok bool) {
	httptransport.WriteJSON(w, 200, map[string]bool{fieldOK: ok})
}
