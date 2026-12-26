package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	conversationsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// opReadLimit is how many messages GET /channel/ops lists: the next one. An
// adapter acknowledges it, delivers, reports, and reads again, so a longer list
// would only be offered twice.
const opReadLimit = 1

// ackReply answers an acknowledgement (design D-17).
type ackReply struct {
	OK bool `json:"ok"`
	// DeliveryTTLSeconds is how long the adapter has to report done or failed;
	// with no report by then the manager fails the message and never resends it.
	// Zero for an adapter whose acknowledgement is only its receipt.
	DeliveryTTLSeconds int `json:"deliveryTtlSeconds"`
	// Consumed is true when the manager consumed the message at the
	// acknowledgement and nothing further is to be reported.
	Consumed bool `json:"consumed"`
}

func (s *Server) handleChannelOps(w http.ResponseWriter, r *http.Request) {
	channelType, ok := adapterParam(w, r)
	if !ok {
		return
	}
	if !scopeAllows(r, channelType) {
		forbidScope(w)
		return
	}
	if !s.contractOK(w, r) {
		return
	}
	wait, _ := strconv.Atoi(r.URL.Query().Get(queryWait))
	if wait > 30 {
		wait = 30
	}
	// THE CHANGE RIDES A CONNECTION THE ADAPTER ALREADY HOLDS.
	//
	// The manager cannot dial an adapter — a ChannelAdapter's port is optional
	// and the contract is pull-only — so a vocabulary change reaches an
	// otherwise idle adapter here, on the poll it is already blocked in. A
	// header rather than a body field, because the empty case is a bodyless 204
	// and giving it a body would change what every existing adapter parses.
	//
	// Computed ONCE per request, before the wait: it is a read of the informer
	// cache, and recomputing it every second of a 30-second poll would buy
	// nothing an adapter can act on any sooner. The revision rides EVERY poll
	// response, since the manager cannot dial an otherwise-idle adapter any
	// other way.
	s.setVocabularyRevision(r.Context(), w)

	// async-command-bus design D-11: OpQueue is bus-backed (sections 5/6),
	// not an in-memory structure only the leader ever populated, so ANY
	// replica claims consistently from the same backing store — the old
	// leader-only refusal here (and leaderProxyMiddleware's proxy attempt
	// for this route) is retired along with it. s.Ops.Read below reads the
	// bus directly; no leader check is needed before it.

	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		// A read changes nothing: an op read here by an adapter that dies before
		// acknowledging is simply offered again.
		if ops := s.Ops.Read(r.Context(), channelType, opReadLimit); len(ops) > 0 {
			httptransport.WriteJSON(w, 200, ops[0])
			return
		}
		if time.Now().After(deadline) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// handleChannelOpAck is POST /channel/ops/{id}/ack, the hand-over (design D-17).
// From it the manager never sends the message again. For a receipt adapter it is
// also the consumption; for the rest the delivery TTL it answers starts now, and
// the adapter reports done or failed within it. Idempotent: a repeat answers the
// same reply. 404 when the message is gone (consumed, expired), 409 when it is
// held but not being offered.

// retiredReply is one retired /channel/* route's 410 body (design D-f): the
// reason it no longer does anything, plus the exact replacement route to
// call instead. Table lives on retiredChannelRoute's call sites, not here.
type retiredReply struct {
	Error       string `json:"error"`
	Replacement string `json:"replacement"`
}

// retiredChannelRoute answers one of the five routes channel-output-only
// retired (design D-f): 410 naming reply as long as the one-release grace
// (s.RetiredRoutesGraceOver) holds, 404 — exactly as any route this mux
// never registered — once it is over. adapterAuth wraps every one of these
// in the route table, so an unauthenticated or wrongly-credentialed caller
// is refused 401 before ever reaching here; this handler itself performs
// NOTHING, the one requirement the spec states beside the status code.
func (s *Server) retiredChannelRoute(reply retiredReply) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.RetiredRoutesGraceOver {
			http.NotFound(w, r)
			return
		}
		httptransport.WriteJSON(w, 410, reply)
	}
}

// handleChannelInbound answered a channel's inbound reply (async-command-bus
// design D-9/conversationsmod.Router.HandleMessage, both removed). A channel is
// output-only now (channel-output-only design D-f): a reply travels as a
// chat signal carrying conversationId, POST /signal/inbound
// (internal/httpapi/replysignal.go), never this route.
func (s *Server) handleChannelInbound(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: a reply is a chat signal",
		Replacement: "POST /signal/inbound with kind chat",
	})(w, r)
}

// handleConversationReopen answered a channel's reopen verb directly
// (reachConversation's binding check, removed with it). Reopening is a
// conversation command now (conversation-commands design D-a/D-b): the
// command surface's own credential is reach, never a channel binding.
func (s *Server) handleConversationReopen(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: reopening a conversation is a command",
		Replacement: "POST /command/conversations/{name}/reopen",
	})(w, r)
}

// handleConversationDelete answered a channel's delete verb directly. See
// handleConversationReopen's doc comment — same migration, same surface.
func (s *Server) handleConversationDelete(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: deleting a conversation is a command",
		Replacement: "POST /command/conversations/{name}/delete",
	})(w, r)
}

// deleteCascadeCommandsForActor lists rootName's own causedBy subtree
// (conversationsmod.Router.Descendants: current state, any depth) and turns it into one
// DeleteCommand per conversation, DEEPEST-FIRST post-order,
// rootName itself last — task 5.10's exact ordering. Every descendant this
// reaches is already Closed by the time its ancestor is (the close cascade
// closes a whole subtree before any of it can be deleted), so there is no
// "not yet closed" case to refuse here.
//
// Descendants resolves on the ROOT'S ID now (conversation-identity Decision
// 6: causedBy.Parent holds ID, not Name), so the root's own record is read
// FIRST, ahead of the subtree walk rather than after it — a root already
// gone (another racing delete) yields an empty rootID, and Descendants of
// an empty ID is empty by the index's own construction (state.ByCausedBy
// excludes an empty Parent), so the walk degenerates to "just the root's
// own delete" rather than erroring.
//
// actor (the /command/* caller's own attribution, channel-output-only
// design D-c) is stamped onto EVERY command, cascade members
// included — so a command-surface delete's attribution survives into every
// task the cascade enqueues, not only the one naming the caller's own named
// target. handleCommandDelete (command.go) is the one caller now that the
// old /channel/* route calling through with an empty actor is retired.
func (s *Server) deleteCascadeCommandsForActor(ctx context.Context, rootName, actor string) ([]any, error) {
	var rootID string
	if root, _, err := s.Conversations.Get(ctx, state.Key(rootName)); err == nil {
		rootID = root.ID
	}
	descendants, err := s.Router.Descendants(ctx, rootID)
	if err != nil {
		return nil, err
	}
	names := deleteCascadeOrder(rootID, rootName, descendants)
	// A name is reused by a later conversation, and the queue suppresses a
	// repeated command id for its dedup window. The record's ID is new for
	// every life of a name, so a delete of the next conversation under the
	// same name is never swallowed as a repeat of the previous one's
	// (DeleteCommand.IdempotencyKey carries it).
	ids := map[string]string{rootName: rootID}
	for i := range descendants {
		ids[descendants[i].Name] = descendants[i].ID
	}
	cmds := make([]any, 0, len(names))
	for _, name := range names {
		cmds = append(cmds, conversationsmod.DeleteCommand{
			Conversation: name, Root: rootName, ConversationID: ids[name], Actor: actor,
		})
	}
	return cmds, nil
}

// deleteCascadeOrder turns a flat descendant list into deepest-first
// post-order, rootName last — a child's own children are visited (and so
// ordered) before it, and rootName is visited only once every other name
// has been. The algorithm itself now lives in conversationsmod.CascadeOrder — the
// close cascade (closeCascadeRequests, task 5.3) needs the SAME ordering,
// so it is written once and shared rather than kept as two copies that
// could drift (this function stays, under its own name, only because
// cascade_delete_test.go already pins it).
func deleteCascadeOrder(rootID, rootName string, descendants []state.ConversationRecord) []string {
	return conversationsmod.CascadeOrder(rootID, rootName, descendants)
}

func phaseOrOpen(conv *state.ConversationRecord) string {
	if conv.Phase == "" {
		return "open"
	}
	return conv.Phase
}

// handleStateGet and handleStatePut are the only callers of AdapterState for
// the channel surface (design D-4) — the channel resolves and scopes exactly
// as it always has, and the value moves through Stores.AdapterState instead
// of a raw annotation patch. Under kube that collection IS the same
// agentops.dev/adapter-state-<key> annotation on this same Channel (task
// 3.3), so this is a call-site change, not a wire change.

// getAdapterState reads one adapter cursor, reporting "" for a key never
// written — the same absent-reads-empty rule the old annotation read gave,
// since a value the handler wrote empty is still present (kube/adapterstate_test.go).
func getAdapterState(ctx context.Context, coll state.Collection[string], key state.Key) (string, error) {
	v, _, err := coll.Get(ctx, key)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// putAdapterState writes v under key: Mutate's get-modify-CAS-retry for a key
// already written, falling back to Create on its first write (Mutate cannot
// get-modify a record that is not there yet) — the same last-write-wins
// outcome the old merge patch gave, now expressed through the contract
// (state-store-generic-contract design D-4, task 3.3's "handlers write
// through Mutate").
func putAdapterState(ctx context.Context, coll state.Collection[string], key state.Key, v string) error {
	_, err := state.Mutate(ctx, coll, key, func(cur *string) error { *cur = v; return nil })
	if !errors.Is(err, state.ErrNotFound) {
		return err
	}
	_, _, err = coll.Create(ctx, key, v)
	if errors.Is(err, state.ErrAlreadyExists) {
		// Lost a race against another writer's first Create: it exists now,
		// so Mutate can get-modify-CAS it.
		_, err = state.Mutate(ctx, coll, key, func(cur *string) error { *cur = v; return nil })
	}
	return err
}
