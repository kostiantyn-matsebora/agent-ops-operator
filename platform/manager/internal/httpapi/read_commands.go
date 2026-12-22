package httpapi

import (
	"context"
	"net/http"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// CommandReadCommand marks a batch of conversation threads read
// (POST /command/conversations/read). Synchronous: the result IS the per-entry
// outcome, so there is nothing to defer.
type CommandReadCommand struct {
	Actor string
	Reads []commandReadEntry
}

// CommandReadResult is the per-entry outcome batch plus its summary counts.
type CommandReadResult struct {
	Results []commandReadOutcome `json:"results"`
	Marked  int                  `json:"marked"`
	Skipped int                  `json:"skipped"`
	Failed  int                  `json:"failed"`
}

func (s *Server) registerReadCommands() {
	_ = command.Register(s.Commands, s.markRead)
}

func (s *Server) markRead(c CommandReadCommand) (CommandReadResult, error) {
	ctx := context.Background()
	results := s.markEntries(ctx, c.Reads)
	marked, skipped, failed := tallyReadOutcomes(results)
	s.emitCommandReadActivity(ctx, c.Actor, marked, skipped, failed)
	return CommandReadResult{Results: results, Marked: marked, Skipped: skipped, Failed: failed}, nil
}

// markEntries marks each (conversation, channel) group once and returns the
// per-entry outcomes in request order.
func (s *Server) markEntries(ctx context.Context, reads []commandReadEntry) []commandReadOutcome {
	results, groups, order := groupReadEntries(reads, time.Now())
	for _, key := range order {
		s.markThreadRead(ctx, key.conversation, key.channel, groups[key], func(i int, outcome, reason string) {
			results[i].Outcome, results[i].Reason = outcome, reason
		})
	}
	return results
}

func (s *Server) decodeCommandRead(r *http.Request) (CommandReadCommand, error) {
	in, err := parseCommandReadBody(r)
	if err != nil {
		return CommandReadCommand{}, err
	}
	return CommandReadCommand{Actor: in.Actor, Reads: in.Reads}, nil
}
