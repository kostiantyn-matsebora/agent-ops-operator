package cqrs

import (
	"errors"
	"testing"
)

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

func TestWrapKeepsTheUnderlyingCauseReachableThroughErrorsIs(t *testing.T) {
	cause := errors.New("underlying domain failure")
	wrapped := Wrap(CodeConflict, "could not apply", cause)

	if wrapped.Code != CodeConflict || wrapped.Detail != "could not apply" {
		t.Fatalf("wrapped: %+v", wrapped)
	}
	if !errors.Is(wrapped, cause) {
		t.Fatal("errors.Is must still reach the domain cause through Wrap")
	}
	if got := wrapped.Unwrap(); !errors.Is(got, cause) {
		t.Fatalf("unwrap: got %v, want %v", got, cause)
	}
}

func TestErrorStringCombinesCodeAndDetail(t *testing.T) {
	e := &Error{Code: CodeNotFound, Detail: "widget 1 not found"}
	if got, want := e.Error(), "not_found: widget 1 not found"; got != want {
		t.Fatalf("error string: got %q, want %q", got, want)
	}
}

func TestNilErrorIsSafeForErrorUnwrapAndValidate(t *testing.T) {
	var e *Error
	if e.Error() != "" {
		t.Fatalf("nil error string: got %q", e.Error())
	}
	if e.Unwrap() != nil {
		t.Fatalf("nil error unwrap: got %v", e.Unwrap())
	}
	if err := e.Validate(); err != nil {
		t.Fatalf("nil error validate: %v", err)
	}
}

func TestErrorWithNoCauseUnwrapsToNil(t *testing.T) {
	e := &Error{Code: CodeInternal, Detail: "boom"}
	if e.Unwrap() != nil {
		t.Fatalf("unwrap with no cause: got %v", e.Unwrap())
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
