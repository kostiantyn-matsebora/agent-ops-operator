package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"io"
	"net/http"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
)

type ChannelOpAckCommand struct{ Adapter, ID string }

type ChannelOpDoneCommand struct {
	ID     string
	Result chat.OpResult
}

// decodeAdapterName reads the adapter parameter, refusing the retired 'type'
// spelling and a missing adapter. The scope check is the caller's.
func decodeAdapterName(r *http.Request) (string, error) {
	if name := r.URL.Query().Get(queryAdapter); name != "" {
		return name, nil
	}
	if r.URL.Query().Get(queryType) != "" {
		return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"}
	}
	return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "missing adapter"}
}

func (s *Server) registerOpsCommands() {
	_ = command.Register(s.Commands, func(c ChannelOpAckCommand) (ackReply, error) {
		receipt, err := s.Ops.Acknowledge(context.Background(), c.Adapter, c.ID)
		switch {
		case errors.Is(err, chat.ErrOpGone):
			return ackReply{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
		case errors.Is(err, chat.ErrOpNotOffered):
			return ackReply{}, &cqrs.Error{Code: cqrs.CodeConflict, Detail: err.Error()}
		case err != nil:
			return ackReply{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: err.Error()}
		}
		reply := ackReply{OK: true, Consumed: receipt.Consumed}
		if !receipt.Consumed {
			reply.DeliveryTTLSeconds = int(receipt.TTL.Round(time.Second).Seconds())
		}
		return reply, nil
	})
	_ = command.Register(s.Commands, func(c ChannelOpDoneCommand) (bool, error) {
		// Duplicate completions are legal (at-least-once) — always succeed.
		s.Ops.Complete(context.Background(), c.ID, c.Result)
		return true, nil
	})
}

func (s *Server) decodeChannelOpAck(r *http.Request) (ChannelOpAckCommand, error) {
	adapter, err := decodeAdapterName(r)
	if err != nil {
		return ChannelOpAckCommand{}, err
	}
	if !scopeAllows(r, adapter) {
		return ChannelOpAckCommand{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
	}
	for k := range r.URL.Query() {
		if k != "adapter" && k != "contract" {
			return ChannelOpAckCommand{}, errUnknownQuery(k)
		}
	}
	return ChannelOpAckCommand{Adapter: adapter, ID: r.PathValue(pathID)}, nil
}

func (s *Server) encodeChannelOpAck(w http.ResponseWriter, reply ackReply) {
	httptransport.WriteJSON(w, 200, reply)
}

func (s *Server) decodeChannelOpDone(r *http.Request) (ChannelOpDoneCommand, error) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var res chat.OpResult
	// An EMPTY body is a valid completion: it is how close-topic reports
	// success, and how any op says "done, nothing to report".
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &res); err != nil {
			return ChannelOpDoneCommand{}, errors.New(errInvalidJSON)
		}
	}
	return ChannelOpDoneCommand{ID: r.PathValue(pathID), Result: res}, nil
}

func (s *Server) encodeChannelOpDone(w http.ResponseWriter, ok bool) {
	httptransport.WriteJSON(w, 200, map[string]bool{fieldOK: ok})
}
