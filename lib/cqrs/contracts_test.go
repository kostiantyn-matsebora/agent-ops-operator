package cqrs

import "testing"

type testCommand struct {
	Base Meta
	Task string
}

func (c testCommand) Meta() Meta { return c.Base }

type testQuery struct {
	Name string
	P    PageRequest
}

func (q testQuery) QueryKind() Kind { return "test-query" }
func (q testQuery) Page() PageRequest { return q.P }

func TestCommandCarriesItsMeta(t *testing.T) {
	c := testCommand{Base: Meta{
		Kind: "close", CommandID: "cmd-1", Key: "conv-a", CorrelationID: "corr-1",
	}, Task: "close it"}
	var cmd Command = c
	m := cmd.Meta()
	if m.Kind != "close" || m.CommandID != "cmd-1" || m.Key != "conv-a" || m.CorrelationID != "corr-1" {
		t.Fatalf("command meta: %+v", m)
	}
}

func TestQueryCarriesKindAndPage(t *testing.T) {
	var q Query = testQuery{Name: "x", P: PageRequest{Limit: 25, Offset: 50}}
	if q.QueryKind() != "test-query" {
		t.Fatalf("kind: %q", q.QueryKind())
	}
	if p := q.Page(); p.Limit != 25 || p.Offset != 50 {
		t.Fatalf("page request: %+v", p)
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
		CodeNotFound, CodePreconditionFailed, CodeForbidden, CodeConflict,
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

func TestParseErrorCodeNormalizesUnknownToInternal(t *testing.T) {
	if got := ParseErrorCode("bogus"); got != CodeInternal {
		t.Fatalf("unknown code: %q", got)
	}
	if got := ParseErrorCode("conflict"); got != CodeConflict {
		t.Fatalf("known code: %q", got)
	}
	if CodeConflict.Retryable() != true || CodeNotFound.Retryable() != false {
		t.Fatal("retryability derived from code")
	}
}