// Package trigger holds the conversations module's edges: the Conversation
// reconciler, the /work* HTTP binding a runtime pod speaks, the "conv" queue's
// consumer and the timers of the module's sweeps. Each turns an event into a
// contract command; no rule lives here (manager-modulith design D9).
package trigger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
)

// The query parameters of GET /work.
const (
	queryConvo = "convo"
	queryPod   = "pod"
	queryWait  = "wait"
)

const (
	fieldError = "error"
	fieldOK    = "ok"
	// maxContextReportBytes bounds /work/context's body; the sidecar's report
	// is a few fields.
	maxContextReportBytes = 16 << 10

	errMissingConvo = "missing convo"
	errInvalidJSON  = "invalid JSON"
	errBadJSONPlain = "bad json"
)

// HTTP is the /work* binding over the shared command processor: what a runtime
// pod and its context-sync sidecar speak to the manager.
type HTTP struct {
	Commands *command.Processor
}

// Work serves GET /work: the next unit of a conversation, claimed for a pod.
// 204 when nothing arrives within the wait.
func (h *HTTP) Work(w http.ResponseWriter, r *http.Request) {
	convo := r.URL.Query().Get(queryConvo)
	if convo == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, map[string]string{fieldError: errMissingConvo})
		return
	}
	wait, _ := strconv.Atoi(r.URL.Query().Get(queryWait))
	claimed, err := command.SendWithContext[contract.ClaimWork, contract.WorkClaimed](h.Commands, r.Context(),
		contract.ClaimWork{Conversation: convo, Pod: r.URL.Query().Get(queryPod), WaitSeconds: wait})
	if err != nil {
		httptransport.WriteJSON(w, http.StatusInternalServerError, map[string]string{fieldError: detailOf(err)})
		return
	}
	if len(claimed.Unit) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	httptransport.WriteJSON(w, http.StatusOK, claimed.Unit)
}

// detailOf is the text of a failure the way the handler wrote it: the library
// wraps a handler's error, and the wire answers with the original words.
func detailOf(err error) string {
	var qe *cqrs.Error
	if errors.As(err, &qe) && qe.Detail != "" {
		return qe.Detail
	}
	return err.Error()
}

// DecodeWorkDone decodes and validates a work report: POST /work/done.
func DecodeWorkDone(r *http.Request) (contract.WorkDone, error) {
	d, err := httptransport.DecodeJSON[contract.WorkDone](r)
	if err != nil {
		return contract.WorkDone{}, errors.New(errInvalidJSON)
	}
	if err := d.Validate(); err != nil {
		return contract.WorkDone{}, err
	}
	return d, nil
}

// EncodeWorkDone answers a recorded report with {"ok":true}.
func EncodeWorkDone(w http.ResponseWriter, _ contract.WorkRecorded) {
	httptransport.WriteJSON(w, http.StatusOK, map[string]bool{fieldOK: true})
}

// DecodeTraceBatch decodes and validates a trace batch: POST /work/trace.
// The body is read to its own byte bound FIRST (API-14's batch bound) and
// refused by size before JSON unmarshalling ever runs — a batch over bound
// is refused for that reason specifically, never a confusing parse failure
// from a body cut off mid-object.
func DecodeTraceBatch(r *http.Request) (contract.TraceBatch, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, contract.MaxTraceBatchBytes+1))
	if err != nil {
		return contract.TraceBatch{}, errors.New(errInvalidJSON)
	}
	if len(body) > contract.MaxTraceBatchBytes {
		return contract.TraceBatch{}, fmt.Errorf("events: batch is %d bytes, at most %d allowed", len(body), contract.MaxTraceBatchBytes)
	}
	var batch contract.TraceBatch
	if err := json.Unmarshal(body, &batch); err != nil {
		return contract.TraceBatch{}, errors.New(errInvalidJSON)
	}
	if err := batch.Validate(); err != nil {
		return contract.TraceBatch{}, err
	}
	return batch, nil
}

// EncodeTraceBatch answers a posted batch with {"ok":true} — the same reply
// whether every event was forwarded to a subscriber or silently discarded
// (API-15): the runtime cannot tell the two apart, and per RT-6/D7 must not
// need to.
func EncodeTraceBatch(w http.ResponseWriter, _ contract.TraceAccepted) {
	httptransport.WriteJSON(w, http.StatusOK, map[string]bool{fieldOK: true})
}

// ContextReport serves POST /work/context. It keeps its own wire convention:
// text/plain http.Error refusals and a 204 on success, not the JSON envelope.
func (h *HTTP) ContextReport(w http.ResponseWriter, r *http.Request) {
	var rep contract.ContextReport
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxContextReportBytes)).Decode(&rep); err != nil {
		http.Error(w, errBadJSONPlain, http.StatusBadRequest)
		return
	}
	_, err := command.SendWithContext[contract.ContextReport, struct{}](h.Commands, r.Context(), rep)
	if err != nil {
		var qe *cqrs.Error
		if errors.As(err, &qe) {
			http.Error(w, qe.Detail, httptransport.StatusFor(qe.Code))
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
