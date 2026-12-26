package trigger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
)

// The HTTP bindings of the delivery contract's ack and done
// (POST /channel/ops/{id}/ack, /done). The route table (still the HTTP edge's)
// runs each through the shared command processor and encodes the result.
const (
	// maxOpResultBytes bounds a completion report's body.
	maxOpResultBytes = 1 << 20
	pathID           = "id"
	queryAdapter     = "adapter"
	queryContract    = "contract"
	queryType        = "type"

	errInvalidJSON       = "invalid JSON"
	errScopeOtherAdapter = "token is scoped to another channel type"
)

// DecodeAcknowledge reads an acknowledgement: the adapter it names must be the
// one the caller's token is scoped to, and no query parameter beside adapter
// and contract is accepted.
func DecodeAcknowledge(r *http.Request) (contract.AcknowledgeOp, error) {
	adapter, err := adapterName(r)
	if err != nil {
		return contract.AcknowledgeOp{}, err
	}
	if scope := httpmux.ScopeFrom(r.Context()); scope != "" && scope != adapter {
		return contract.AcknowledgeOp{}, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: errScopeOtherAdapter}
	}
	for k := range r.URL.Query() {
		if k != queryAdapter && k != queryContract {
			return contract.AcknowledgeOp{}, fmt.Errorf("unknown query parameter %q", k)
		}
	}
	return contract.AcknowledgeOp{Adapter: adapter, ID: r.PathValue(pathID)}, nil
}

// adapterName reads the adapter parameter, refusing the retired 'type'
// spelling and a missing adapter. The scope check is the caller's.
func adapterName(r *http.Request) (string, error) {
	if name := r.URL.Query().Get(queryAdapter); name != "" {
		return name, nil
	}
	if r.URL.Query().Get(queryType) != "" {
		return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"}
	}
	return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "missing adapter"}
}

// EncodeAcknowledged answers an acknowledgement: `{"ok":true,
// "deliveryTtlSeconds":n,"consumed":b}`.
func EncodeAcknowledged(w http.ResponseWriter, a contract.OpAcknowledged) {
	httptransport.WriteJSON(w, http.StatusOK, struct {
		OK                 bool `json:"ok"`
		DeliveryTTLSeconds int  `json:"deliveryTtlSeconds"`
		Consumed           bool `json:"consumed"`
	}{OK: true, DeliveryTTLSeconds: a.DeliveryTTLSeconds, Consumed: a.Consumed})
}

// DecodeComplete reads a completion report. An EMPTY body is a valid
// completion: it is how close-topic reports success, and how any op says
// "done, nothing to report" — which is why this is not a plain JSON decode.
func DecodeComplete(r *http.Request) (contract.CompleteOp, error) {
	c := contract.CompleteOp{ID: r.PathValue(pathID)}
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxOpResultBytes))
	if len(bytes.TrimSpace(body)) == 0 {
		return c, nil
	}
	var res struct {
		ThreadID string `json:"threadId"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return contract.CompleteOp{}, errors.New(errInvalidJSON)
	}
	c.ThreadID, c.Error = res.ThreadID, res.Error
	return c, nil
}

// EncodeOK answers a command whose whole reply is `{"ok":true}`.
func EncodeOK[R any](w http.ResponseWriter, _ R) {
	httptransport.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
