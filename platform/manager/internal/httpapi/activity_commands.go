package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
)

// ActivityReportCommand records an adapter's telemetry event
// (POST /activity). The payload is the reported event plus the caller's
// scope; the handler attributes and emits it.
type ActivityReportCommand struct {
	Report reportedEvent
	Scope  string
}

func (s *Server) registerActivityCommands() {
	_ = command.Register(s.Commands, func(c ActivityReportCommand) (bool, error) {
		reporter := c.Scope
		if reporter == "" {
			reporter = c.Report.Adapter
		}
		from, to := c.Report.From, c.Report.To
		if from == nil {
			from = activity.Node(activity.NodeChannelAdapter, reporter)
		}
		if to == nil {
			to = activity.Node(activity.NodeManager, activity.NodeManager)
		}
		s.Activity.Emit(activity.Event{
			Kind: c.Report.Kind, From: from, To: to, Status: c.Report.Status,
			Conversation: c.Report.Conversation, OpID: c.Report.OpID,
			LatencyMs: c.Report.LatencyMs, Detail: c.Report.Detail, Adapter: reporter,
		})
		return true, nil
	})
}

func (s *Server) activityReportBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Sync(s.Commands,
		func(r *http.Request) (ActivityReportCommand, error) {
			if s.Activity == nil {
				return ActivityReportCommand{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: errActivityDisabled}
			}
			scope, _ := r.Context().Value(adapterScopeKey{}).(string)
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1 << 20))
			var in reportedEvent
			if err := json.Unmarshal(body, &in); err != nil || in.Kind == "" {
				return ActivityReportCommand{}, errors.New(`need {"kind",...}`)
			}
			switch {
			case scope == "" && in.Adapter == "":
				return ActivityReportCommand{}, errors.New("the master token must name the reporting adapter")
			case scope != "" && in.Adapter != "" && in.Adapter != scope:
				return ActivityReportCommand{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "an adapter may only report events attributed to itself"}
			}
			return ActivityReportCommand{Report: in, Scope: scope}, nil
		},
		func(w http.ResponseWriter, ok bool) { writeJSON(w, 202, map[string]bool{"ok": ok}) })
}