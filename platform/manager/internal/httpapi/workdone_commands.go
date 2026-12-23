package httpapi

import (
	"context"
	"errors"
	"net/http"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
)

func (s *Server) registerWorkDoneCommands() {
	_ = command.Register(s.Commands, s.finishWork)
}

// finishWork is pure: the report payload in, success out. It runs the domain
// logic with the processor's base context.
func (s *Server) finishWork(d workDone) (okReply, error) {
	if err := s.processWorkDone(context.Background(), d); err != nil {
		return okReply{}, err
	}
	return acknowledgement(), nil
}

func (s *Server) decodeWorkDone(r *http.Request) (workDone, error) {
	d, err := httptransport.DecodeJSON[workDone](r)
	if err != nil {
		return workDone{}, errors.New(errInvalidJSON)
	}
	if err := validateReport(&d); err != nil {
		return workDone{}, err
	}
	return d, nil
}
