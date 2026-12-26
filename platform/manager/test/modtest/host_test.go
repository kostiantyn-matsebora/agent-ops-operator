package modtest

import (
	"context"
	"errors"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// The stub module: one command that writes its own state, one query that
// reads it, and one trigger.
type (
	remember struct{ Key, Value string }
	recall   struct{ Key string }
	note     struct{ Value string }
)

type stubTrigger struct{ started chan struct{} }

func (s stubTrigger) Start(ctx context.Context) error {
	close(s.started)
	<-ctx.Done()
	return nil
}

var noteByValue = state.NewIndex("value", func(n *note) (string, bool) { return n.Value, true })

func stubEntry(notes state.Collection[note], tr stubTrigger) Entry {
	const name kernel.ModuleName = "stub"
	return func(env Env) ([]Trigger, error) {
		if err := Register(env, name, func(c remember) (note, error) {
			rec, _, err := notes.Create(context.Background(), state.Key(c.Key), note{Value: c.Value})
			return rec, err
		}); err != nil {
			return nil, err
		}
		if err := RegisterQuery(env, name, func(q recall) (note, error) {
			rec, _, err := notes.Get(context.Background(), state.Key(q.Key))
			if errors.Is(err, state.ErrNotFound) {
				return note{}, kernel.Refuse(kernel.CodeNotFound, "no note "+q.Key)
			}
			return rec, err
		}); err != nil {
			return nil, err
		}
		return []Trigger{tr}, nil
	}
}

func newStub(t *testing.T) (*Host, state.Collection[note], stubTrigger) {
	t.Helper()
	h := New(t)
	notes := NewMemoryCollection(state.Decl[note]{Name: "notes", Indexes: []state.Index[note]{noteByValue}})
	tr := stubTrigger{started: make(chan struct{})}
	h.Compose("stub", stubEntry(notes, tr))
	return h, notes, tr
}

func TestAStubModuleRunsOverTheMemoryBusAndItsOwnState(t *testing.T) {
	h, notes, tr := newStub(t)
	<-tr.started // the trigger the entry returned is running

	got, err := Send[remember, note](h, "stub", remember{Key: "a", Value: "hello"})
	if err != nil || got.Value != "hello" {
		t.Fatalf("Send = %+v, %v", got, err)
	}
	if rec, _, getErr := notes.Get(context.Background(), "a"); getErr != nil || rec.Value != "hello" {
		t.Fatalf("the command did not write the module's own state: %+v, %v", rec, getErr)
	}
	resp, err := Ask[recall, note](h, "stub", recall{Key: "a"})
	if err != nil || resp.Data.Value != "hello" {
		t.Fatalf("Ask = %+v, %v", resp, err)
	}
}

func TestAHandlerRefusalKeepsItsCode(t *testing.T) {
	h, _, _ := newStub(t)
	_, err := Ask[recall, note](h, "stub", recall{Key: "missing"})
	if got := kernel.CodeOf(err); got != kernel.CodeNotFound {
		t.Fatalf("code = %q, want %q (err %v)", got, kernel.CodeNotFound, err)
	}
}

func TestACallToAnAbsentModuleIsRefusedNotPanicked(t *testing.T) {
	h, _, _ := newStub(t)

	_, err := Send[remember, note](h, "signals", remember{Key: "a"})
	assertAbsent(t, err, "signals")

	resp, err := Ask[recall, note](h, "signals", recall{Key: "a"})
	assertAbsent(t, err, "signals")
	if resp.Err == nil {
		t.Fatal("the response must carry the refusal too")
	}
}

func assertAbsent(t *testing.T, err error, module kernel.ModuleName) {
	t.Helper()
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("err = %v, want a refusal caused by ErrModuleAbsent", err)
	}
	var r *kernel.Refusal
	if !errors.As(err, &r) || !cqrs.KnownCode(r.Code) || r.Code != kernel.CodeUnavailable {
		t.Fatalf("err = %v, want a refusal from the closed vocabulary", err)
	}
	if want := `unavailable: module "` + string(module) + `" is not composed`; err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
}

func TestACommandNobodyRegisteredIsRefusedByTheProcessor(t *testing.T) {
	h := New(t)
	h.Compose("empty", func(Env) ([]Trigger, error) { return nil, nil })
	_, err := Send[remember, note](h, "empty", remember{})
	if got := kernel.CodeOf(err); got != kernel.CodeNotFound {
		t.Fatalf("code = %q, want %q (err %v)", got, kernel.CodeNotFound, err)
	}
}

func TestMemoryCollectionHonoursTheContract(t *testing.T) {
	ctx := context.Background()
	c := NewMemoryCollection(state.Decl[note]{Name: "notes", Indexes: []state.Index[note]{noteByValue}})

	if _, _, err := c.Get(ctx, "k"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Get missing = %v", err)
	}
	_, rev, err := c.Create(ctx, "k", note{Value: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, dupErr := c.Create(ctx, "k", note{}); !errors.Is(dupErr, state.ErrAlreadyExists) {
		t.Fatalf("second Create = %v", dupErr)
	}
	rev2, err := c.Update(ctx, "k", rev, note{Value: "v2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Update(ctx, "k", rev, note{Value: "stale"}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale Update = %v", err)
	}
	if _, err := c.Update(ctx, "gone", rev, note{}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Update missing = %v", err)
	}
	if got, err := c.List(ctx, noteByValue, "v2"); err != nil || len(got) != 1 {
		t.Fatalf("List v2 = %v, %v", got, err)
	}
	if got, _ := c.List(ctx, noteByValue, "v1"); len(got) != 0 {
		t.Fatalf("List v1 after update = %v", got)
	}
	other := state.NewIndex("other", func(n *note) (string, bool) { return "", false })
	if _, err := c.List(ctx, other, ""); !errors.Is(err, state.ErrUnknownIndex) {
		t.Fatalf("undeclared index = %v", err)
	}
	if err := c.DeleteAt(ctx, "k", rev); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale DeleteAt = %v", err)
	}
	if err := c.DeleteAt(ctx, "k", rev2); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteAt(ctx, "k", rev2); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("DeleteAt missing = %v", err)
	}
	if err := c.Delete(ctx, "k"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Delete missing = %v", err)
	}
	if _, _, err := c.Create(ctx, "d", note{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Watch(ctx, ""); kernel.CodeOf(err) != kernel.CodeUnavailable {
		t.Fatalf("Watch = %v, want an unavailable refusal", err)
	}
}
