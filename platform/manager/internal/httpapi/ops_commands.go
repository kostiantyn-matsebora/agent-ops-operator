package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
)

// maxOpResultBytes bounds a completion report's body.
const maxOpResultBytes = 1 << 20

// ChannelOpAckCommand hands a read op over to its adapter
// (POST /channel/ops/{id}/ack).
type ChannelOpAckCommand struct{ Adapter, ID string }

// ChannelOpDoneCommand reports an acknowledged op's outcome
// (POST /channel/ops/{id}/done).
type ChannelOpDoneCommand struct {
	ID     string
	Result chat.OpResult
}

func (s *Server) registerOpsCommands() {
	_ = command.Register(s.Commands, s.acknowledgeOp)
	_ = command.Register(s.Commands, s.completeOp)
}

func (s *Server) acknowledgeOp(c ChannelOpAckCommand) (ackReply, error) {
	receipt, err := s.Ops.Acknowledge(context.Background(), c.Adapter, c.ID)
	if err != nil {
		return ackReply{}, ackRefusal(err)
	}
	return newAckReply(receipt), nil
}

// ackRefusal maps an acknowledgement failure to its recorded refusal.
func ackRefusal(err error) *cqrs.Error {
	switch {
	case errors.Is(err, chat.ErrOpGone):
		return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
	case errors.Is(err, chat.ErrOpNotOffered):
		return &cqrs.Error{Code: cqrs.CodeConflict, Detail: err.Error()}
	default:
		return &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: err.Error()}
	}
}

// newAckReply tells the adapter how long it has to report: nothing when the
// manager consumed the message at the acknowledgement.
func newAckReply(receipt chat.Receipt) ackReply {
	reply := ackReply{OK: true, Consumed: receipt.Consumed}
	if !receipt.Consumed {
		reply.DeliveryTTLSeconds = int(receipt.TTL.Round(time.Second).Seconds())
	}
	return reply
}

// completeOp records the outcome. Duplicate completions are legal
// (at-least-once), so it always succeeds.
func (s *Server) completeOp(c ChannelOpDoneCommand) (okReply, error) {
	s.Ops.Complete(context.Background(), c.ID, c.Result)
	return acknowledgement(), nil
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

func (s *Server) decodeChannelOpAck(r *http.Request) (ChannelOpAckCommand, error) {
	adapter, err := decodeAdapterName(r)
	if err != nil {
		return ChannelOpAckCommand{}, err
	}
	if !scopeAllows(r, adapter) {
		return ChannelOpAckCommand{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: errScopeOtherAdapter}
	}
	for k := range r.URL.Query() {
		if !isOpsQueryParam(k) {
			return ChannelOpAckCommand{}, errUnknownQuery(k)
		}
	}
	return ChannelOpAckCommand{Adapter: adapter, ID: r.PathValue(pathID)}, nil
}

func (s *Server) decodeChannelOpDone(r *http.Request) (ChannelOpDoneCommand, error) {
	res, err := decodeOpResult(r)
	if err != nil {
		return ChannelOpDoneCommand{}, err
	}
	return ChannelOpDoneCommand{ID: r.PathValue(pathID), Result: res}, nil
}

// decodeOpResult reads a completion report. An EMPTY body is a valid
// completion: it is how close-topic reports success, and how any op says
// "done, nothing to report" — which is why this is not DecodeJSON.
func decodeOpResult(r *http.Request) (chat.OpResult, error) {
	var res chat.OpResult
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxOpResultBytes))
	if len(bytes.TrimSpace(body)) == 0 {
		return res, nil
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return chat.OpResult{}, errors.New(errInvalidJSON)
	}
	return res, nil
}
