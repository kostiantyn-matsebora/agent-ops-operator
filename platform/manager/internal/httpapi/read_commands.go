package httpapi

import (
	"context"
	"net/http"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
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
	Results []commandReadOutcome
	Marked  int
	Skipped int
	Failed  int
}

func (s *Server) registerReadCommands() {
	_ = command.Register(s.Commands, func(c CommandReadCommand) (CommandReadResult, error) {
		ctx := context.Background()
		results, groups, order := groupReadEntries(c.Reads, time.Now())
		for _, key := range order {
			s.markThreadRead(ctx, key.conversation, key.channel, groups[key], func(i int, outcome, reason string) {
				results[i].Outcome, results[i].Reason = outcome, reason
			})
		}
		marked, skipped, failed := tallyReadOutcomes(results)
		s.emitCommandReadActivity(ctx, c.Actor, marked, skipped, failed)
		return CommandReadResult{Results: results, Marked: marked, Skipped: skipped, Failed: failed}, nil
	})
}

func (s *Server) commandReadBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Sync(s.Commands,
		func(r *http.Request) (CommandReadCommand, error) {
			in, err := parseCommandReadBody(r)
			if err != nil {
				return CommandReadCommand{}, err
			}
			return CommandReadCommand{Actor: in.Actor, Reads: in.Reads}, nil
		},
		func(w http.ResponseWriter, res CommandReadResult) {
			writeJSON(w, 200, map[string]any{
				"results": res.Results, "marked": res.Marked, "skipped": res.Skipped, "failed": res.Failed,
			})
		})
}