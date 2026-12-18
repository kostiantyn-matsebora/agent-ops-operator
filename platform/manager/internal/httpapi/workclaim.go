package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"context"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// The endpoints of the input-consumer (design
// conversation-inputs-on-convoy-queues, D6/D12): GET /work claims (server.go),
// POST /work/renew keeps the claim, POST /work/failed gives it back as failed,
// POST /work/done (unchanged) settles it. The claim's lease token never leaves
// the manager: it is read off the conversation's Inflight, which every replica
// reads, so any replica answers any of these.

const (
	// RuntimeContractVersion is the runtime specification this manager speaks
	// (docs/contracts/runtime.md). 6.0.0 moved the poll into the pod's
	// input-consumer and the harness behind the run API, so a runtime that polls
	// for itself no longer conforms.
	RuntimeContractVersion = "6.0.0"

	// errConsumerRequired is the 400 body a caller that sends no consumer
	// gets: an old runtime that still polls for itself, refused by name.
	errConsumerRequired = "consumer required; this manager speaks runtime contract " + RuntimeContractVersion + " (run API)"

	// maxConsumerLen bounds a consumer identity: a pod name is at most 253.
	maxConsumerLen = 253
	// maxWorkClaimBody bounds a renew or failed request.
	maxWorkClaimBody = 64 << 10
	// maxFailureDetail bounds the free text of a failure, in bytes.
	maxFailureDetail = 1000
)

// Why a renew or failed request is refused with 409.
const (
	reasonLeaseLost     = "lease-lost"
	reasonWrongRun      = "wrong-run"
	reasonWrongConsumer = "wrong-consumer"
)

// failureReasonPattern is the shape of a failure reason: a lower-case word with
// dashes. The vocabulary is open (a third-party runtime has its own), the shape
// is not, so a reason is safe to put in a status text and a task detail.
var failureReasonPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// heldRef names the claim a renew or failed request is about.
type heldRef struct {
	Convo    string `json:"convo"`
	RunID    string `json:"runId"`
	Consumer string `json:"consumer"`
}

// failedRequest is POST /work/failed's body.
type failedRequest struct {
	heldRef
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// leaseDuration is the bus-wide lease a claim runs before it lapses unrenewed.
func (s *Server) leaseDuration() (time.Duration, bool) {
	lr, ok := s.Bus.(commandbus.LeaseReporter)
	if !ok {
		return 0, false
	}
	return lr.LeaseDuration(), true
}

// heldUnit returns the unit ic's consumer already holds, when its claim is
// still the live one. The unit is re-derived from the claimed input rather than
// stored: the input is the bus's record, and the run id is the one the claim
// was dispatched under.
func (s *Server) heldUnit(ctx context.Context, ic dispatch.ItemContext, consumer string) (dispatch.WorkUnit, bool, error) {
	inf := ic.Conv.Inflight
	if inf == nil || inf.Consumer != consumer {
		return dispatch.WorkUnit{}, false, nil
	}
	task, held, err := s.liveClaim(ctx, inf)
	if err != nil || !held {
		return dispatch.WorkUnit{}, false, err
	}
	payload, err := convinput.Decode(task.Payload)
	if err != nil {
		return dispatch.WorkUnit{}, false, fmt.Errorf("decode held input %s: %w", task.UID, err)
	}
	unit, err := dispatch.NextForItem(ic, s.resolvePayload(ctx), inf.DispatchedAt, payload.Item)
	if err != nil {
		return dispatch.WorkUnit{}, false, fmt.Errorf("resolve work unit for held input %s: %w", task.UID, err)
	}
	unit.RunID = inf.RunID
	return unit, true, nil
}

// liveClaim reads inf's claim and reports whether it is still the live one:
// running under the lease token the record holds.
func (s *Server) liveClaim(ctx context.Context, inf *state.InflightRun) (commandbus.Task, bool, error) {
	if s.Bus == nil || inf.TaskUID == "" {
		return commandbus.Task{}, false, nil
	}
	task, err := s.Bus.GetTask(ctx, inf.TaskUID)
	if errors.Is(err, commandbus.ErrNotFound) {
		return commandbus.Task{}, false, nil
	}
	if err != nil {
		return commandbus.Task{}, false, fmt.Errorf("read held claim %s: %w", inf.TaskUID, err)
	}
	_, err = commandbus.LeaseTokenOf(task, convinput.ClaimOf(inf))
	return task, err == nil, nil
}

// handleWorkRenew extends the lease of the claim the caller holds.
func (s *Server) handleWorkRenew(w http.ResponseWriter, r *http.Request) {
	var ref heldRef
	if !decodeWorkBody(w, r, &ref) {
		return
	}
	conv, inf, ok := s.heldClaim(r.Context(), w, ref)
	if !ok {
		return
	}
	lease, ok := s.leaseDuration()
	renewer, canRenew := s.Bus.(commandbus.Renewer)
	if !ok || !canRenew {
		writeJSON(w, 500, map[string]string{"error": fmt.Sprintf("command bus %T cannot renew a lease", s.Bus)})
		return
	}
	token, err := convinput.HeldLease(r.Context(), s.Bus, inf)
	if err == nil {
		err = renewer.Renew(r.Context(), inf.TaskUID, token)
	}
	if err != nil {
		if errors.Is(err, commandbus.ErrLeaseLost) || errors.Is(err, commandbus.ErrNotFound) {
			refuseWorkClaim(w, reasonLeaseLost, "the claim on "+conv.Name+" lapsed or was taken")
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]int64{"leaseMs": lease.Milliseconds()})
}

// handleWorkFailed gives the caller's claim back as a failed attempt: the bus
// chooses the delay, the attempt is recorded on the conversation, and the last
// one tells the person (chat.Router.FailInputAttempt).
func (s *Server) handleWorkFailed(w http.ResponseWriter, r *http.Request) {
	var req failedRequest
	if !decodeWorkBody(w, r, &req) {
		return
	}
	if !failureReasonPattern.MatchString(req.Reason) {
		writeJSON(w, 400, map[string]string{"error": "reason must be a lower-case word such as timeout, cancelled, harness-exited or run-lost"})
		return
	}
	ctx := r.Context()
	conv, inf, ok := s.heldClaim(ctx, w, req.heldRef)
	if !ok {
		return
	}
	if s.Router == nil {
		writeJSON(w, 500, map[string]string{"error": "no router configured to record a failed attempt"})
		return
	}
	err := s.Router.FailInputAttempt(ctx, &conv, inf, chat.AttemptFailure{
		Reason: req.Reason, Detail: truncateDetail(req.Detail), Timing: chat.BackedOff,
	})
	if errors.Is(err, commandbus.ErrLeaseLost) {
		refuseWorkClaim(w, reasonLeaseLost, "the claim on "+conv.Name+" lapsed or was taken")
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := s.endFailedRun(ctx, &conv, inf); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{})
}

// endFailedRun clears the failed run from the record and moves the phase: the
// input is waiting to be delivered again (Queued) unless it dead-lettered with
// nothing else behind it. A Closed conversation stays Closed.
func (s *Server) endFailedRun(ctx context.Context, conv *state.ConversationRecord, inf *state.InflightRun) error {
	key := state.Key(conv.Name)
	now := time.Now().UTC()
	if _, err := state.Mutate(ctx, s.Conversations, key, func(c *state.ConversationRecord) error {
		if c.Inflight != nil && c.Inflight.RunID == inf.RunID {
			c.Inflight = nil
		}
		c.LastActivity = &now
		return nil
	}); err != nil {
		return fmt.Errorf("clear failed run %s of %s: %w", inf.RunID, conv.Name, err)
	}
	waiting, err := s.inputIsWaiting(ctx, conv.Name, inf.TaskUID)
	if err != nil {
		return err
	}
	desired := state.PhaseIdle
	if waiting {
		desired = state.PhaseQueued
	}
	return s.setPhaseUnlessClosed(ctx, conv.Name, desired)
}

// inputIsWaiting reports whether the conversation has an input to run: the one
// just failed, backing off before its next delivery, or another behind it.
func (s *Server) inputIsWaiting(ctx context.Context, name, failedTaskUID string) (bool, error) {
	task, err := s.Bus.GetTask(ctx, failedTaskUID)
	switch {
	case err == nil && task.State == commandbus.StateRetrying:
		return true, nil
	case err != nil && !errors.Is(err, commandbus.ErrNotFound):
		return false, fmt.Errorf("read failed claim %s: %w", failedTaskUID, err)
	}
	pending, err := convinput.Pending(ctx, s.Bus, name)
	if err != nil {
		return false, fmt.Errorf("check pending inputs for %s: %w", name, err)
	}
	return pending, nil
}

// heldClaim resolves the claim ref names and checks the caller holds it,
// answering 400 for a request missing a field, 404 for a conversation that is
// not there and 409 for a claim that is not the caller's. ok is false once it
// has answered.
func (s *Server) heldClaim(ctx context.Context, w http.ResponseWriter, ref heldRef) (state.ConversationRecord, *state.InflightRun, bool) {
	if ref.Convo == "" || ref.RunID == "" || ref.Consumer == "" {
		writeJSON(w, 400, map[string]string{"error": "convo, runId and consumer are required"})
		return state.ConversationRecord{}, nil, false
	}
	conv, _, err := s.conversationByID(ctx, ref.Convo)
	if err != nil {
		code := 500
		if errors.Is(err, state.ErrNotFound) {
			code = 404
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return state.ConversationRecord{}, nil, false
	}
	inf := conv.Inflight
	switch {
	case inf == nil:
		refuseWorkClaim(w, reasonLeaseLost, conv.Name+" holds no run")
	case inf.RunID != ref.RunID:
		refuseWorkClaim(w, reasonWrongRun, "the run held on "+conv.Name+" is not "+ref.RunID)
	case inf.Consumer != ref.Consumer:
		refuseWorkClaim(w, reasonWrongConsumer, "the run held on "+conv.Name+" belongs to another consumer")
	default:
		return conv, inf, true
	}
	return state.ConversationRecord{}, nil, false
}

func refuseWorkClaim(w http.ResponseWriter, reason, message string) {
	writeJSON(w, http.StatusConflict, map[string]string{"error": message, "reason": reason})
}

// decodeWorkBody reads a bounded JSON body into v, answering 400 itself.
func decodeWorkBody(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWorkClaimBody))
	if err != nil || json.Unmarshal(body, v) != nil {
		writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
		return false
	}
	return true
}

// truncateDetail cuts free text to its bound without splitting a character.
func truncateDetail(detail string) string {
	if len(detail) <= maxFailureDetail {
		return detail
	}
	cut := detail[:maxFailureDetail]
	for !utf8.ValidString(cut) && cut != "" {
		cut = cut[:len(cut)-1]
	}
	return strings.TrimSpace(cut)
}
