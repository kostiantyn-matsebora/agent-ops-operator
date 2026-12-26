package trigger

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
)

func postTo(path, body string) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(body))
	r.SetPathValue("id", "op-1")
	return r
}

func TestAnEmptyCompletionIsASuccess(t *testing.T) {
	got, err := DecodeComplete(postTo("/channel/ops/op-1/done", "  "))
	if err != nil || got != (contract.CompleteOp{ID: "op-1"}) {
		t.Fatalf("an empty body is how close-topic reports success: %+v, %v", got, err)
	}
}

func TestACompletionCarriesTheAdaptersThreadAndError(t *testing.T) {
	got, err := DecodeComplete(postTo("/x", `{"threadId":"t-1","error":"rate limited"}`))
	if err != nil || got.ThreadID != "t-1" || got.Error != "rate limited" || got.ID != "op-1" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := DecodeComplete(postTo("/x", "{not json")); err == nil || err.Error() != errInvalidJSON {
		t.Fatalf("malformed JSON is refused with the one shared message, got %v", err)
	}
}

func TestAnAcknowledgementNeedsItsAdapterAndRefusesAnotherScope(t *testing.T) {
	var ce *cqrs.Error
	if _, err := DecodeAcknowledge(postTo("/x", "")); !errors.As(err, &ce) || ce.Code != cqrs.CodeInvalidCommand {
		t.Fatalf("a missing adapter is invalid_command: %v", err)
	}
	if _, err := DecodeAcknowledge(postTo("/x?type=tg", "")); !errors.As(err, &ce) || !strings.Contains(ce.Detail, "renamed") {
		t.Fatalf("the retired 'type' spelling names its replacement: %v", err)
	}
	if _, err := DecodeAcknowledge(postTo("/x?adapter=tg&extra=1", "")); err == nil || !strings.Contains(err.Error(), `"extra"`) {
		t.Fatalf("an unknown query parameter is refused by name: %v", err)
	}
	scoped := postTo("/x?adapter=tg", "")
	scoped = scoped.WithContext(httpmux.WithScope(scoped.Context(), "slack"))
	if _, err := DecodeAcknowledge(scoped); !errors.As(err, &ce) || ce.Code != cqrs.CodeForbidden {
		t.Fatalf("a token scoped to another adapter is forbidden: %v", err)
	}
	got, err := DecodeAcknowledge(postTo("/x?adapter=tg&contract=4", ""))
	if err != nil || got != (contract.AcknowledgeOp{Adapter: "tg", ID: "op-1"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAnAcknowledgementIsEncodedWithItsDeliveryTTL(t *testing.T) {
	rec := httptest.NewRecorder()
	EncodeAcknowledged(rec, contract.OpAcknowledged{DeliveryTTLSeconds: 600})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deliveryTtlSeconds":600`) ||
		!strings.Contains(rec.Body.String(), `"consumed":false`) || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
