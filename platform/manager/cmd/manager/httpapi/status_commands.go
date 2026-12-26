package httpapi

import (
	"context"
	"errors"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
)

// okReply is the {"ok":true} acknowledgement most sync commands answer with.
type okReply struct {
	OK bool `json:"ok"`
}

// acknowledgement is the {"ok":true} reply, built fresh so no package-level
// value is shared.
func acknowledgement() okReply { return okReply{OK: true} }

// encodeSyncJSON is the generic sync-command encoder: 200 with the result as
// JSON. A result whose wire shape IS its data needs no encoder of its own.
func encodeSyncJSON[R any](w http.ResponseWriter, res R) {
	httptransport.WriteJSON(w, http.StatusOK, res)
}

// readyReport is an adapter's report of whether the object it serves works,
// shared by the channel and signal-source status routes.
type readyReport struct {
	Ready   bool   `json:"ready"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// condition renders the report as the object's Ready condition: the reason
// defaults from the verdict, and a reported reason overrides it.
func (rep readyReport) condition() metav1.Condition {
	return adapterkit.ReadyReport{Ready: rep.Ready, Reason: rep.Reason, Message: rep.Message}.Condition()
}

// decodeReadyReport reads the report body, refusing anything that is not JSON.
func decodeReadyReport(r *http.Request) (readyReport, error) {
	rep, err := httptransport.DecodeJSON[readyReport](r)
	if err != nil {
		return readyReport{}, errors.New(errInvalidJSON)
	}
	return rep, nil
}

// reportReady patches one Ready condition onto an object's status. The caller
// has already fetched obj; conds points into its status.
func (s *Server) reportReady(ctx context.Context, obj client.Object, conds *[]metav1.Condition, rep readyReport) error {
	return adapterkit.PatchReady(ctx, s.Client, obj, conds, rep.condition())
}

// decodeChannelStatus reads an adapter's report on a Channel it serves into the
// channels module's own command. The module patches the condition.
func (s *Server) decodeChannelStatus(r *http.Request) (channelscontract.SetChannelStatus, error) {
	name, err := s.decodeChannel(r, r.PathValue(pathName))
	if err != nil {
		return channelscontract.SetChannelStatus{}, err
	}
	rep, err := decodeReadyReport(r)
	if err != nil {
		return channelscontract.SetChannelStatus{}, err
	}
	return channelscontract.SetChannelStatus{Channel: name, Ready: rep.Ready, Reason: rep.Reason, Message: rep.Message}, nil
}
