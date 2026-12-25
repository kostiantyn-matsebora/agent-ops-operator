package httpapi

import (
	"errors"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
)

// breaker lazily builds the storage breaker, so a zero-valued Server (tests)
// works without wiring one. When the manager wires a shared instance, this
// returns that instance and both edges — reports and provisioning — feed it.
func (s *Server) breaker() *storagebreaker.Breaker {
	s.breakerOnce.Do(func() {
		if s.StorageBreaker == nil {
			s.StorageBreaker = storagebreaker.New()
		}
	})
	return s.StorageBreaker
}

// composeConversations registers the conversations module's handlers on a
// processor the Server built itself, over the Server's own dependencies. A
// Server the manager wires gets the shared processor with the module already
// composed, and never reaches this.
func (s *Server) composeConversations() {
	work := s.conversationWork()
	_ = errors.Join(
		work.RegisterVerbs(s.Commands),
		command.RegisterWithContext(s.Commands, work.ClaimWork),
		command.Register(s.Commands, work.FinishWork),
		command.Register(s.Commands, work.RecordContextReport),
	)
}

// conversationWork is the conversations module's work service over the
// Server's own dependencies.
func (s *Server) conversationWork() *convhandler.Work {
	var ops *convhandler.Outbox
	if s.Ops != nil {
		ops = convhandler.NewOutbox(convhandler.Peers{Commands: s.Commands, Queries: s.Queries})
	}
	return &convhandler.Work{
		Client: s.Client, Reader: s.Reader, Conversations: s.Conversations, Runs: s.Runs, Blobs: s.Blobs,
		Inputs: s.Inputs, Namespaces: s.Namespaces, Activity: s.Activity, Router: s.Router,
		StorageBreaker: s.breaker(), Commands: s.Commands, Queries: s.Queries, Ops: ops,
	}
}
