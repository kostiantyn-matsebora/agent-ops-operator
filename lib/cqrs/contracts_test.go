package cqrs

import "testing"

func TestMetaCarriesDeliveryAndTracingIdentity(t *testing.T) {
	m := Meta{CommandID: "cmd-1", Key: "conv-a", CorrelationID: "corr-1"}
	if m.CommandID != "cmd-1" || m.Key != "conv-a" || m.CorrelationID != "corr-1" {
		t.Fatalf("meta: %+v", m)
	}
}

func TestQueryResponseCarriesItsPage(t *testing.T) {
	r := QueryResponse[[]string]{Data: []string{"a", "b"}, Page: Page{Limit: 2, Offset: 0, Total: 10}}
	if err := r.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if r.Page.Limit != 2 || r.Page.Offset != 0 || r.Page.Total != 10 {
		t.Fatalf("page: %+v", r.Page)
	}
}

func TestRefusalCarriesErrorAndNoData(t *testing.T) {
	ok := QueryResponse[string]{Err: &Error{Code: CodeUnavailable, Detail: "down"}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("refusal validate: %v", err)
	}
	both := QueryResponse[string]{Data: "rows", Err: &Error{Code: CodeConflict, Detail: "x"}}
	if err := both.Validate(); err == nil {
		t.Fatal("a query response with both data and an error must be refused")
	}
}

func TestErrorCodeOutsideTheClosedSetIsRefused(t *testing.T) {
	for _, code := range []ErrorCode{
		CodeNotFound, CodePreconditionFailed, CodeUnauthorized, CodeForbidden, CodeConflict,
		CodeUnavailable, CodeInvalidCommand, CodeInternal,
	} {
		if err := (&Error{Code: code, Detail: "x"}).Validate(); err != nil {
			t.Fatalf("closed code %q refused: %v", code, err)
		}
	}
	for _, raw := range []string{"", "bogus", "NOT_FOUND", "timeout"} {
		e := &Error{Code: ErrorCode(raw), Detail: "x"}
		if err := e.Validate(); err == nil {
			t.Fatalf("code %q outside the closed set must be refused", raw)
		}
	}
}
