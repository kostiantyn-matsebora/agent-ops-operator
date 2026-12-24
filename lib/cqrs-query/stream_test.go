package query

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// WatchWidget is a streaming query's routing-key type.
type WatchWidget struct {
	ID string
}

// WidgetEvent is one event a streaming query's feed carries.
type WidgetEvent struct {
	ID    string
	Value int
}

func TestRegisterStreamExecuteStreamDeliversEventsOverTheFeed(t *testing.T) {
	p := NewProcessor()
	err := RegisterStream(p, func(ctx context.Context, q WatchWidget) (<-chan WidgetEvent, error) {
		ch := make(chan WidgetEvent, 2)
		ch <- WidgetEvent{ID: q.ID, Value: 1}
		ch <- WidgetEvent{ID: q.ID, Value: 2}
		close(ch)
		return ch, nil
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	feed, err := ExecuteStream[WatchWidget, WidgetEvent](p, context.Background(), WatchWidget{ID: "w1"})
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}

	var got []WidgetEvent
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev, ok := <-feed:
			if !ok {
				if len(got) != 2 || got[0].Value != 1 || got[1].Value != 2 {
					t.Fatalf("unexpected events: %+v", got)
				}
				return
			}
			got = append(got, ev)
		case <-deadline:
			t.Fatal("timed out waiting for the feed to close")
		}
	}
}

func TestExecuteStreamOnUnregisteredTypeReturnsNotFound(t *testing.T) {
	p := NewProcessor()

	_, err := ExecuteStream[WatchWidget, WidgetEvent](p, context.Background(), WatchWidget{ID: "missing"})
	if err == nil {
		t.Fatal("expected an error for an unregistered stream type")
	}
	var qe *cqrs.Error
	if !errors.As(err, &qe) {
		t.Fatalf("expected a *cqrs.Error, got %T", err)
	}
	if qe.Code != cqrs.CodeNotFound {
		t.Fatalf("expected CodeNotFound, got %q", qe.Code)
	}
}

func TestRegisterStreamRefusesANilHandler(t *testing.T) {
	p := NewProcessor()
	if err := RegisterStream[WatchWidget, WidgetEvent](p, nil); err == nil {
		t.Fatal("expected RegisterStream to refuse a nil handler")
	}
}

func TestRegisterStreamRefusesASecondRegistrationOfTheSameType(t *testing.T) {
	p := NewProcessor()
	h := func(_ context.Context, _ WatchWidget) (<-chan WidgetEvent, error) {
		ch := make(chan WidgetEvent)
		close(ch)
		return ch, nil
	}
	if err := RegisterStream(p, h); err != nil {
		t.Fatalf("first RegisterStream: %v", err)
	}
	if err := RegisterStream(p, h); err == nil {
		t.Fatal("expected the second registration of the same stream type to be refused")
	}
}

func TestExecuteStreamPropagatesTheHandlerOpenError(t *testing.T) {
	p := NewProcessor()
	refusal := &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: "source down"}
	err := RegisterStream(p, func(_ context.Context, _ WatchWidget) (<-chan WidgetEvent, error) {
		return nil, refusal
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	_, err = ExecuteStream[WatchWidget, WidgetEvent](p, context.Background(), WatchWidget{ID: "x"})
	var qe *cqrs.Error
	if !errors.As(err, &qe) {
		t.Fatalf("expected a *cqrs.Error, got %T", err)
	}
	if qe.Code != cqrs.CodeUnavailable {
		t.Fatalf("expected the handler's own refusal code preserved, got %q", qe.Code)
	}
}

func TestExecuteStreamClosesTheConnectionContextStopsTheFeedEventually(t *testing.T) {
	p := NewProcessor()
	err := RegisterStream(p, func(ctx context.Context, q WatchWidget) (<-chan WidgetEvent, error) {
		ch := make(chan WidgetEvent)
		go func() {
			defer close(ch)
			<-ctx.Done()
		}()
		return ch, nil
	})
	if err != nil {
		t.Fatalf("RegisterStream: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	feed, err := ExecuteStream[WatchWidget, WidgetEvent](p, ctx, WatchWidget{ID: "w1"})
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	cancel()

	select {
	case _, ok := <-feed:
		if ok {
			t.Fatal("expected the feed to close once the context ends")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the feed to close after cancellation")
	}
}
