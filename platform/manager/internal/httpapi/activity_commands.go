package httpapi

import (
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
)

// ActivityReportCommand records an adapter's telemetry event
// (POST /activity). The payload is the reported event plus the caller's
// scope; the handler attributes and emits it.
type ActivityReportCommand struct {
	Report reportedEvent
	Scope  string
}

func (s *Server) registerActivityCommands() {
	_ = command.Register(s.Commands, s.reportActivity)
}

func (s *Server) reportActivity(c ActivityReportCommand) (okReply, error) {
	s.Activity.Emit(c.event())
	return acknowledgement(), nil
}

// reporter names who the event is attributed to: the caller's scope, or the
// adapter a master-token caller named.
func (c ActivityReportCommand) reporter() string {
	if c.Scope != "" {
		return c.Scope
	}
	return c.Report.Adapter
}

// event completes the report's endpoints (an adapter to the manager unless
// it named its own) and renders it as the emitted event.
func (c ActivityReportCommand) event() activity.Event {
	reporter := c.reporter()
	from, to := c.Report.From, c.Report.To
	if from == nil {
		from = activity.Node(activity.NodeChannelAdapter, reporter)
	}
	if to == nil {
		to = activity.Node(activity.NodeManager, activity.NodeManager)
	}
	return activity.Event{
		Kind: c.Report.Kind, From: from, To: to, Status: c.Report.Status,
		Conversation: c.Report.Conversation, OpID: c.Report.OpID,
		LatencyMs: c.Report.LatencyMs, Detail: c.Report.Detail, Adapter: reporter,
	}
}

func (s *Server) decodeActivityReport(r *http.Request) (ActivityReportCommand, error) {
	if s.Activity == nil {
		return ActivityReportCommand{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: errActivityDisabled}
	}
	in, err := httptransport.DecodeJSON[reportedEvent](r)
	if err != nil || in.Kind == "" {
		return ActivityReportCommand{}, errors.New(`need {"kind",...}`)
	}
	scope := httpmux.ScopeFrom(r.Context())
	if err := checkAttribution(scope, in.Adapter); err != nil {
		return ActivityReportCommand{}, err
	}
	return ActivityReportCommand{Report: in, Scope: scope}, nil
}

// checkAttribution refuses a report no adapter stands behind: a master token
// must name the adapter, and a scoped one may only report for itself.
func checkAttribution(scope, named string) error {
	switch {
	case scope == "" && named == "":
		return errors.New("the master token must name the reporting adapter")
	case scope != "" && named != "" && named != scope:
		return &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "an adapter may only report events attributed to itself"}
	}
	return nil
}

// encodeActivityAccepted answers 202: the event is recorded, not yet shown.
func encodeActivityAccepted(w http.ResponseWriter, res okReply) {
	httptransport.WriteJSON(w, http.StatusAccepted, res)
}
