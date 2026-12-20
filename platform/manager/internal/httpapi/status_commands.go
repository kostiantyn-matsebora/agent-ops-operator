package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// ChannelStatusCommand sets a channel's Ready condition
// (POST /channel/channels/{name}/status).
type ChannelStatusCommand struct {
	Channel string
	Ready   bool
	Reason  string
	Message string
}

func (s *Server) registerStatusCommands() {
	_ = command.Register(s.Commands, func(c ChannelStatusCommand) (bool, error) {
		var ch agentopsv1alpha1.Channel
		if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: c.Channel}, &ch); err != nil {
			return false, err
		}
		cond := metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "AdapterReady"}
		if !c.Ready {
			cond.Status = metav1.ConditionFalse
			cond.Reason = "AdapterError"
		}
		if c.Reason != "" {
			cond.Reason = c.Reason
		}
		cond.Message = c.Message
		patch := client.MergeFrom(ch.DeepCopy())
		apimeta.SetStatusCondition(&ch.Status.Conditions, cond)
		if err := s.Client.Status().Patch(context.Background(), &ch, patch); err != nil {
			return false, err
		}
		return true, nil
	})
}

func (s *Server) channelStatusBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Sync(s.Commands,
		func(r *http.Request) (ChannelStatusCommand, error) {
			name := r.PathValue("name")
			var ch agentopsv1alpha1.Channel
			if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
				return ChannelStatusCommand{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("unknown channel %q", name)}
			}
			if !scopeAllows(r, ch.Spec.Adapter) {
				return ChannelStatusCommand{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
			}
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1 << 20))
			var in struct {
				Ready   bool   `json:"ready"`
				Reason  string `json:"reason,omitempty"`
				Message string `json:"message,omitempty"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				return ChannelStatusCommand{}, errors.New(errInvalidJSON)
			}
			return ChannelStatusCommand{Channel: ch.Name, Ready: in.Ready, Reason: in.Reason, Message: in.Message}, nil
		},
		func(w http.ResponseWriter, ok bool) { writeJSON(w, 200, map[string]bool{"ok": ok}) })
}