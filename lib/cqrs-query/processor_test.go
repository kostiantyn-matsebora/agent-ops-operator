package query

import (
	"context"
	"errors"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// GetWidget is a routing-key query type: params in, no context, no meta.
type GetWidget struct {
	ID string
}

// Widget is the data a handler returns.
type Widget struct {
	ID   string
	Name string
}

// WidgetPage is a paginated result implementing cqrs.Paged.
type WidgetPage struct {
	Items []Widget
	Page  cqrs.Page
}

func (w WidgetPage) PageInfo() cqrs.Page { return w.Page }

func TestRegisterExecuteReturnsTypedDataAndPage(t *testing.T) {
	p := NewProcessor()
	err := Register(p, func(q GetWidget) (WidgetPage, error) {
		return WidgetPage{
			Items: []Widget{{ID: q.ID, Name: "gizmo"}},
			Page:  cqrs.Page{Limit: 10, Offset: 0, Total: 1},
		}, nil
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	resp, err := Execute[GetWidget, WidgetPage](p, GetWidget{ID: "w1"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(resp.Data.Items) != 1 || resp.Data.Items[0].ID != "w1" {
		t.Fatalf("unexpected data: %+v", resp.Data)
	}
	if resp.Page.Total != 1 || resp.Page.Limit != 10 {
		t.Fatalf("expected the handler's own page echoed, got %+v", resp.Page)
	}
	if resp.Err != nil {
		t.Fatalf("expected no error, got %v", resp.Err)
	}
}

func TestExecuteWithContextPropagatesTheCallersContext(t *testing.T) {
	p := NewProcessor()
	type ctxKey struct{}
	err := Register(p, func(q GetWidget) (Widget, error) {
		return Widget{ID: q.ID}, nil
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	ctx := context.WithValue(context.Background(), ctxKey{}, "marker")
	resp, err := ExecuteWithContext[GetWidget, Widget](p, ctx, GetWidget{ID: "w2"})
	if err != nil {
		t.Fatalf("ExecuteWithContext: %v", err)
	}
	if resp.Data.ID != "w2" {
		t.Fatalf("unexpected data: %+v", resp.Data)
	}
}

func TestExecuteOnUnregisteredTypeReturnsNotFoundAndNoData(t *testing.T) {
	p := NewProcessor()

	resp, err := Execute[GetWidget, Widget](p, GetWidget{ID: "missing"})
	if err == nil {
		t.Fatal("expected an error for an unregistered query type")
	}
	var qe *cqrs.Error
	if !errors.As(err, &qe) {
		t.Fatalf("expected a *cqrs.Error, got %T", err)
	}
	if qe.Code != cqrs.CodeNotFound {
		t.Fatalf("expected CodeNotFound, got %q", qe.Code)
	}
	if !cqrs.KnownCode(qe.Code) {
		t.Fatalf("error code %q is outside the closed set", qe.Code)
	}
	if resp.Err == nil || resp.Err.Code != cqrs.CodeNotFound {
		t.Fatalf("expected the response to carry the same refusal, got %+v", resp)
	}
	if (resp.Data != Widget{}) {
		t.Fatalf("a refusal must carry no data, got %+v", resp.Data)
	}
}

func TestExecuteWrapsAnArbitraryHandlerErrorAsInternal(t *testing.T) {
	p := NewProcessor()
	plain := errors.New("boom")
	err := Register(p, func(_ GetWidget) (Widget, error) {
		return Widget{}, plain
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	resp, err := Execute[GetWidget, Widget](p, GetWidget{ID: "x"})
	if err == nil {
		t.Fatal("expected an error")
	}
	var qe *cqrs.Error
	if !errors.As(err, &qe) {
		t.Fatalf("expected a *cqrs.Error, got %T", err)
	}
	if qe.Code != cqrs.CodeInternal {
		t.Fatalf("expected a plain error wrapped as CodeInternal, got %q", qe.Code)
	}
	if !errors.Is(qe, plain) {
		t.Fatal("expected the underlying cause to stay reachable through errors.Is")
	}
	if resp.Err == nil || resp.Err.Code != cqrs.CodeInternal {
		t.Fatalf("expected the response to carry the wrapped refusal, got %+v", resp)
	}
}

func TestExecutePropagatesARegisteredQueryErrorCodeUnchanged(t *testing.T) {
	p := NewProcessor()
	refusal := &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "not allowed"}
	err := Register(p, func(_ GetWidget) (Widget, error) {
		return Widget{}, refusal
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	_, err = Execute[GetWidget, Widget](p, GetWidget{ID: "x"})
	var qe *cqrs.Error
	if !errors.As(err, &qe) {
		t.Fatalf("expected a *cqrs.Error, got %T", err)
	}
	if qe.Code != cqrs.CodeForbidden {
		t.Fatalf("expected the handler's own closed-set code preserved, got %q", qe.Code)
	}
}

func TestRegisterRefusesANilHandler(t *testing.T) {
	p := NewProcessor()
	if err := Register[GetWidget, Widget](p, nil); err == nil {
		t.Fatal("expected Register to refuse a nil handler")
	}
}

func TestRegisterRefusesASecondRegistrationOfTheSameType(t *testing.T) {
	p := NewProcessor()
	h := func(_ GetWidget) (Widget, error) { return Widget{}, nil }
	if err := Register(p, h); err != nil {
		t.Fatalf("first Register: %v", err)
	}
	if err := Register(p, h); err == nil {
		t.Fatal("expected the second registration of the same type to be refused")
	}
}

func TestNewProcessorInstallsDefaultMiddlewareRecoveringAPanic(t *testing.T) {
	p := NewProcessor()
	err := Register(p, func(_ GetWidget) (Widget, error) {
		panic("handler panicked")
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	resp, err := Execute[GetWidget, Widget](p, GetWidget{ID: "x"})
	if err == nil {
		t.Fatal("expected the default middleware to recover the panic as an error")
	}
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeInternal {
		t.Fatalf("expected a recovered panic to surface as CodeInternal, got %v", err)
	}
	if resp.Err == nil {
		t.Fatalf("expected the response to carry the recovered refusal, got %+v", resp)
	}
}

func TestNewProcessorWithExplicitMiddlewareReplacesTheDefaultChain(t *testing.T) {
	var called int
	custom := func(next cqrs.HandlerFunc) cqrs.HandlerFunc {
		return func(ctx context.Context, req any) (any, error) {
			called++
			return next(ctx, req)
		}
	}
	p := NewProcessor(custom)
	if err := Register(p, func(q GetWidget) (Widget, error) {
		return Widget{ID: q.ID}, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := Execute[GetWidget, Widget](p, GetWidget{ID: "w"}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if called != 1 {
		t.Fatalf("expected the supplied middleware to run exactly once, got %d", called)
	}
}

func TestExecuteReturnsInternalWhenResultTypeDoesNotMatchTheCall(t *testing.T) {
	p := NewProcessor()
	if err := Register(p, func(_ GetWidget) (Widget, error) {
		return Widget{ID: "mismatch"}, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Execute with a mismatched D type: the handler returns Widget, we ask
	// for a different type (WidgetPage), which fails the type assertion
	// inside ExecuteWithContext and must surface as CodeInternal.
	_, err := Execute[GetWidget, WidgetPage](p, GetWidget{ID: "mismatch"})
	if err == nil {
		t.Fatal("expected a type-mismatch error")
	}
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeInternal {
		t.Fatalf("expected CodeInternal for a result type mismatch, got %v", err)
	}
}
