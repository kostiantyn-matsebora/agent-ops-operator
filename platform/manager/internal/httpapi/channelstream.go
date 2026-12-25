package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
)

// channelStreamPoll is how often the stream looks for a message it has not yet
// pushed: a read of the bus, never a write.
const channelStreamPoll = 200 * time.Millisecond

// The SSE events this stream carries: one offered op, and a vocabulary
// revision change.
const (
	eventOp         = "op"
	eventVocabulary = "vocabulary"
)

// vocabularyPoll is how often the stream looks for a changed vocabulary revision.
const vocabularyPoll = time.Second

// streamBatch bounds how many unacknowledged messages one read lists.
const streamBatch = 16

// streamWriteTimeout bounds one frame's write: a client that is gone without a
// FIN stops draining its socket, and the write fails instead of blocking the
// handler for as long as TCP takes to notice.
var streamWriteTimeout = 15 * time.Second

// handleChannelOpsStream is GET /channel/ops/stream, the transport a receipt
// adapter (OpQueue.ReceiptAdapters: the console) reads its messages on (design
// D-17). Every other adapter, Telegram among them, reads GET /channel/ops and is
// told so with a 404.
//
// channelStreamPreflight answers every refusal the stream owes before it
// opens, and reports false once it has written one.
func (s *Server) channelStreamPreflight(w http.ResponseWriter, r *http.Request) (string, bool) {
	adapter, ok := adapterParam(w, r)
	if !ok {
		return "", false
	}
	if !scopeAllows(r, adapter) {
		forbidScope(w)
		return "", false
	}
	if !s.contractOK(w, r) || !onlyParams(w, r, "adapter", "contract") {
		return "", false
	}
	if !s.Ops.IsReceipt(adapter) {
		httptransport.WriteJSON(w, http.StatusNotFound, map[string]string{fieldError: "adapter " + adapter + " reads its ops from GET /channel/ops, not a stream"})
		return "", false
	}
	return adapter, true
}

// One SSE event `op` per message, oldest first, `data:` = the op as JSON. The
// stream only reads: it claims, leases and deletes nothing. A message is the
// adapter's once it POSTs /channel/ops/{id}/ack, at which point the manager
// consumes it. A message pushed and never acknowledged (the adapter died, the
// connection dropped) is still unacknowledged, so the next connection is pushed
// it again; within one connection it is pushed once. The server learns a client
// is gone from a failed write or the closed request, and simply returns.
func (s *Server) handleChannelOpsStream(w http.ResponseWriter, r *http.Request) {
	adapter, ok := s.channelStreamPreflight(w, r)
	if !ok {
		return
	}
	s.setVocabularyRevision(r.Context(), w)
	// The stream takes the adapter and contract parameters the preflight has
	// already validated, so the pump skips ServeSSE's since-only guard.
	httptransport.PumpSSE(w, r, s.keepAlive(), streamWriteTimeout, func(ctx context.Context, _ string) (<-chan httptransport.Frame, error) {
		return s.openOpsFeed(ctx, adapter), nil
	})
}

// openOpsFeed is the ops stream's per-connection feed: an `op` frame for each
// offered message not yet pushed, and a `vocabulary` frame when the revision
// changes after connect.
func (s *Server) openOpsFeed(ctx context.Context, adapter string) <-chan httptransport.Frame {
	out := make(chan httptransport.Frame)
	lastRevision := s.vocabularyRevision(ctx)
	go func() {
		defer close(out)
		s.relayOps(ctx, adapter, lastRevision, frameSender(ctx, out))
	}()
	return out
}

// relayOps pushes offered ops and vocabulary changes until the context ends or
// a send fails.
func (s *Server) relayOps(ctx context.Context, adapter, lastRevision string, send func(httptransport.Frame) bool) {
	pushed := map[string]bool{}
	poll := time.NewTicker(channelStreamPoll)
	defer poll.Stop()
	vocabulary := time.NewTicker(vocabularyPoll)
	defer vocabulary.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			if !s.pushUnseen(ctx, adapter, pushed, func(op *channelshandler.Op) bool { return send(opFrame(op)) }) {
				return
			}
		case <-vocabulary.C:
			if !s.announceVocabularyChange(ctx, &lastRevision, send) {
				return
			}
		}
	}
}

// announceVocabularyChange sends a `vocabulary` frame when the revision differs
// from the last one seen, and records it. False when the send failed.
//
// The long-poll stamps the revision on every response; a stream has one
// response, so a change after connect is its own event.
func (s *Server) announceVocabularyChange(ctx context.Context, last *string, send func(httptransport.Frame) bool) bool {
	rev := s.vocabularyRevision(ctx)
	if rev == *last {
		return true
	}
	*last = rev
	return send(vocabularyFrame(rev))
}

// pushUnseen writes every offered message not yet pushed on this connection, and
// forgets the ones no longer offered (acknowledged, so there is nothing left to
// suppress). False when a write failed and the connection is done.
func (s *Server) pushUnseen(ctx context.Context, adapter string, pushed map[string]bool, push func(*channelshandler.Op) bool) bool {
	offered := s.Ops.Read(ctx, adapter, streamBatch)
	still := make(map[string]bool, len(offered))
	for _, op := range offered {
		still[op.ID] = true
		if pushed[op.ID] {
			continue
		}
		if !push(op) {
			return false
		}
		pushed[op.ID] = true
	}
	for id := range pushed {
		if !still[id] {
			delete(pushed, id)
		}
	}
	return true
}

// opFrame encodes one `op` event.
func opFrame(op *channelshandler.Op) httptransport.Frame {
	data, err := json.Marshal(op)
	if err != nil {
		data = []byte("{}")
	}
	return httptransport.Frame{Event: eventOp, ID: op.ID, Data: data}
}

// vocabularyFrame announces a vocabulary revision change.
func vocabularyFrame(revision string) httptransport.Frame {
	data, _ := json.Marshal(map[string]string{fieldRevision: revision})
	return httptransport.Frame{Event: eventVocabulary, Data: data}
}
