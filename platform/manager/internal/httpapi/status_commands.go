package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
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
	cond := metav1.Condition{Type: conditionReady, Status: metav1.ConditionTrue, Reason: reasonAdapterReady}
	if !rep.Ready {
		cond.Status = metav1.ConditionFalse
		cond.Reason = reasonAdapterError
	}
	if rep.Reason != "" {
		cond.Reason = rep.Reason
	}
	cond.Message = rep.Message
	return cond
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
	snapshot, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("snapshot %T: not a client.Object", obj)
	}
	patch := client.MergeFrom(snapshot)
	apimeta.SetStatusCondition(conds, rep.condition())
	if err := s.Client.Status().Patch(ctx, obj, patch); err != nil {
		return fmt.Errorf("patch ready condition: %w", err)
	}
	return nil
}

// ChannelStatusCommand sets a channel's Ready condition
// (POST /channel/channels/{name}/status).
type ChannelStatusCommand struct {
	Channel string
	Report  readyReport
}

func (s *Server) registerStatusCommands() {
	_ = command.Register(s.Commands, s.setChannelStatus)
}

func (s *Server) setChannelStatus(c ChannelStatusCommand) (okReply, error) {
	ctx := context.Background()
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: c.Channel}, &ch); err != nil {
		return okReply{}, fmt.Errorf("get channel %s: %w", c.Channel, err)
	}
	if err := s.reportReady(ctx, &ch, &ch.Status.Conditions, c.Report); err != nil {
		return okReply{}, err
	}
	return acknowledgement(), nil
}

func (s *Server) decodeChannelStatus(r *http.Request) (ChannelStatusCommand, error) {
	name, err := s.decodeChannel(r, r.PathValue(pathName))
	if err != nil {
		return ChannelStatusCommand{}, err
	}
	rep, err := decodeReadyReport(r)
	if err != nil {
		return ChannelStatusCommand{}, err
	}
	return ChannelStatusCommand{Channel: name, Report: rep}, nil
}
