package cqrstest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

func TestQueryTestIsCreateCallAssert(t *testing.T) {
	h := NewQueryHarness(t)
	RegisterQuery(h, "list", func(prefix string) ([]string, error) {
		return []string{prefix + "-a", prefix + "-b"}, nil
	})

	resp, err := ExecuteQuery[string, []string](h, cqrs.Query[string]{Kind: "list", Params: "x"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(resp.Data) != 2 || resp.Data[0] != "x-a" {
		t.Fatalf("data: %v", resp.Data)
	}
}

func TestQueryRefusalCarriesErrorAndNoData(t *testing.T) {
	h := NewQueryHarness(t)
	RegisterQuery(h, "missing", func(struct{}) (string, error) {
		return "", &cqrs.Error{Code: cqrs.CodeNotFound, Detail: "gone"}
	})

	resp, err := ExecuteQuery[struct{}, string](h, cqrs.Query[struct{}]{Kind: "missing"})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
	if resp.Data != "" || resp.Err == nil {
		t.Fatalf("a refusal carries no data: %+v", resp)
	}
}

// A paginated result reports its own page; the response echoes it. The handler
// stays pure — it returns its data, and the data carries its page.
type pagedResult struct {
	Items []string
	total int
}

func (p pagedResult) PageInfo() cqrs.Page { return cqrs.Page{Limit: 2, Offset: 0, Total: p.total} }

func TestPaginatedQueryEchoesItsPage(t *testing.T) {
	h := NewQueryHarness(t)
	RegisterQuery(h, "page", func(struct{}) (pagedResult, error) {
		return pagedResult{Items: []string{"a", "b"}, total: 10}, nil
	})

	resp, err := ExecuteQuery[struct{}, pagedResult](h, cqrs.Query[struct{}]{Kind: "page"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if resp.Page.Total != 10 || resp.Page.Limit != 2 {
		t.Fatalf("page: %+v, want total 10 limit 2", resp.Page)
	}
}

func TestUnknownQueryKindIsRefused(t *testing.T) {
	h := NewQueryHarness(t)
	_, err := ExecuteQuery[struct{}, string](h, cqrs.Query[struct{}]{Kind: "nope"})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
}
// A query leaves no task: executing one submits nothing to the async
// transport sitting beside it.
func TestQueryLeavesNoTask(t *testing.T) {
	ch := NewCommandHarness(t)
	qh := NewQueryHarness(t)
	RegisterQuery(qh, "read", func(struct{}) (string, error) { return "data", nil })

	if _, err := ExecuteQuery[struct{}, string](qh, cqrs.Query[struct{}]{Kind: "read"}); err != nil {
		t.Fatalf("execute: %v", err)
	}

	// Nothing was queued: a claim finds no task before its deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	task, err := ch.Transport.Claim(ctx, Queue, "probe")
	if err == nil || task.UID != "" {
		t.Fatalf("a query must leave no task, claim got %+v err %v", task, err)
	}
}
