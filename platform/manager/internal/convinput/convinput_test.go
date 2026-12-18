package convinput

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// errConvinputBoom is the deliberate failure every fake Bus wrapper below
// reports, standing in for a bus outage.
var errConvinputBoom = errors.New("boom")

// peekFailingBus fails every Peek, forwarding everything else to the real
// bus it wraps.
type peekFailingBus struct{ commandbus.Bus }

func (peekFailingBus) Peek(context.Context, commandbus.Queue, int) ([]commandbus.Task, error) {
	return nil, errConvinputBoom
}

// listKeyFailingBus fails every ListKey, forwarding everything else.
type listKeyFailingBus struct{ commandbus.Bus }

func (listKeyFailingBus) ListKey(context.Context, commandbus.Queue, commandbus.Key) ([]commandbus.Task, error) {
	return nil, errConvinputBoom
}

// TestDecodeRejectsMalformedJSON covers Decode's own error path: the wire
// format is opaque JSON, and a corrupt payload must be reported, never
// panic or silently decode to a zero value.
func TestDecodeRejectsMalformedJSON(t *testing.T) {
	if _, err := Decode([]byte("not json")); err == nil {
		t.Fatal("want an error decoding malformed JSON")
	}
}

// TestEncodeDecodeRoundTrips pins Encode/Decode as inverses for a normal
// payload.
func TestEncodeDecodeRoundTrips(t *testing.T) {
	p := Payload{Item: state.InputItem{ID: "i1", Type: state.InputTask, Payload: "hi"}}
	got, err := Decode(p.Encode())
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Item.ID != "i1" || got.Item.Payload != "hi" {
		t.Fatalf("got %+v, want the original item back", got.Item)
	}
}

// TestSubmitRefusesANilBus covers Submit's own "no command bus configured"
// guard — a caller wired with no bus (a test fixture, or a misconfigured
// install) must get a named error, not a nil-pointer panic.
func TestSubmitRefusesANilBus(t *testing.T) {
	_, err := Submit(context.Background(), nil, "conv-1", "cmd-1", state.InputItem{ID: "i1"})
	if err == nil {
		t.Fatal("want an error submitting with no bus configured")
	}
}

// TestSubmitRequiresConversationAndCommandID covers Submit's own validation
// of its two required keys.
func TestSubmitRequiresConversationAndCommandID(t *testing.T) {
	for _, tc := range []struct {
		name, conversation, commandID string
	}{
		{"empty conversation", "", "cmd-1"},
		{"empty commandID", "conv-1", ""},
		{"both empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Submit(context.Background(), memory.Open(), tc.conversation, tc.commandID, state.InputItem{ID: "i1"})
			if err == nil {
				t.Fatal("want an error when conversation or commandID is empty")
			}
		})
	}
}

// TestWaitingPropagatesAPeekFailure covers Waiting's own error wrap — a bus
// outage reading the queue must be reported, not read as "nothing waiting".
func TestWaitingPropagatesAPeekFailure(t *testing.T) {
	_, err := Waiting(context.Background(), peekFailingBus{memory.Open()}, "conv-1")
	if !errors.Is(err, errConvinputBoom) {
		t.Fatalf("err = %v, want it wrapping the Peek failure", err)
	}
}

// TestAllWithANilBusAnswersNoneNotAnError covers All's own nil-bus guard,
// same convention Waiting documents for a test wiring none.
func TestAllWithANilBusAnswersNoneNotAnError(t *testing.T) {
	got, err := All(context.Background(), nil, "conv-1")
	if err != nil {
		t.Fatalf("want no error with a nil bus, got %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("want none, got %v", got)
	}
}

// TestAllPropagatesAListKeyFailure covers All's own KeyLister error wrap —
// distinct from falling back to Waiting, since listKeyFailingBus DOES
// implement commandbus.KeyLister, just one that fails.
func TestAllPropagatesAListKeyFailure(t *testing.T) {
	_, err := All(context.Background(), listKeyFailingBus{memory.Open()}, "conv-1")
	if !errors.Is(err, errConvinputBoom) {
		t.Fatalf("err = %v, want it wrapping the ListKey failure", err)
	}
}

// TestAllPropagatesADecodeFailureFromAMalformedTask covers decodeItems' own
// error path, reached through All's KeyLister branch: a task whose payload
// is not valid JSON (corruption, or a producer on an incompatible wire
// version) must be reported, not silently skipped.
func TestAllPropagatesADecodeFailureFromAMalformedTask(t *testing.T) {
	bus := memory.Open()
	if _, err := bus.Submit(context.Background(), commandbus.SubmitRequest{
		Queue: Queue, CommandID: "cmd-1", Key: "conv-1", Payload: []byte("not json"),
	}); err != nil {
		t.Fatalf("seed a malformed task: %v", err)
	}
	if _, err := All(context.Background(), bus, "conv-1"); err == nil {
		t.Fatal("want the malformed payload's decode failure to propagate")
	}
}

// TestPendingKeysWithANilBusAnswersAnEmptyNonNilMap covers PendingKeys' own
// nil-bus guard.
func TestPendingKeysWithANilBusAnswersAnEmptyNonNilMap(t *testing.T) {
	got, err := PendingKeys(context.Background(), nil)
	if err != nil {
		t.Fatalf("want no error with a nil bus, got %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("want an empty, non-nil map, got %v", got)
	}
}

// TestPendingKeysPropagatesAPeekFailure covers PendingKeys' own error wrap.
func TestPendingKeysPropagatesAPeekFailure(t *testing.T) {
	_, err := PendingKeys(context.Background(), peekFailingBus{memory.Open()})
	if !errors.Is(err, errConvinputBoom) {
		t.Fatalf("err = %v, want it wrapping the Peek failure", err)
	}
}

// TestPendingKeysCollectsEveryDistinctKeyOffered covers the loop building
// the key set from more than one conversation's own head-of-queue input,
// each counted once.
func TestPendingKeysCollectsEveryDistinctKeyOffered(t *testing.T) {
	bus := memory.Open()
	ctx := context.Background()
	if _, err := Submit(ctx, bus, "conv-a", "cmd-a", state.InputItem{ID: "i1"}); err != nil {
		t.Fatalf("submit conv-a: %v", err)
	}
	if _, err := Submit(ctx, bus, "conv-b", "cmd-b", state.InputItem{ID: "i2"}); err != nil {
		t.Fatalf("submit conv-b: %v", err)
	}

	got, err := PendingKeys(ctx, bus)
	if err != nil {
		t.Fatalf("PendingKeys: %v", err)
	}
	if !got["conv-a"] || !got["conv-b"] || len(got) != 2 {
		t.Fatalf("got %v, want exactly conv-a and conv-b", got)
	}
}

func TestDeadWithANilBusAnswersNone(t *testing.T) {
	dead, err := Dead(context.Background(), nil, "conv-1")
	if err != nil || dead != nil {
		t.Fatalf("Dead(nil bus) = %+v err=%v, want none", dead, err)
	}
}

func TestDeadKeepsOnlyTheConversationsOwnDeadInputs(t *testing.T) {
	backing := memory.New()
	bus := backing.Bus()
	ctx := context.Background()
	for _, conv := range []string{"conv-1", "conv-2"} {
		if _, err := Submit(ctx, bus, conv, "i-"+conv, state.InputItem{ID: "i-" + conv, Type: state.InputTask, Payload: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	for n := 0; n < 5; n++ { // conv-1's input dies of lapsed leases, conv-2's is untouched
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := bus.(commandbus.KeyClaimer).ClaimKey(cctx, Queue, "conv-1", "pod-a")
		cancel()
		if err != nil {
			t.Fatalf("claim %d: %v", n+1, err)
		}
		backing.Advance(backing.LeaseDuration() + time.Second)
	}
	one, err := Dead(ctx, bus, "conv-1")
	if err != nil || len(one) != 1 || one[0].Key != "conv-1" {
		t.Fatalf("Dead(conv-1) = %+v err=%v, want its one dead input", one, err)
	}
	if two, err := Dead(ctx, bus, "conv-2"); err != nil || len(two) != 0 {
		t.Fatalf("Dead(conv-2) = %+v err=%v, want none", two, err)
	}
}

type deadLettersFailingBus struct{ commandbus.Bus }

func (deadLettersFailingBus) DeadLetters(context.Context, commandbus.Queue) ([]commandbus.Task, error) {
	return nil, errConvinputBoom
}

func TestDeadPropagatesADeadLettersFailure(t *testing.T) {
	_, err := Dead(context.Background(), deadLettersFailingBus{memory.Open()}, "conv-1")
	if !errors.Is(err, errConvinputBoom) {
		t.Fatalf("Dead error = %v, want the bus failure wrapped", err)
	}
}

// TestReadyIn pins when a conversation's head input is reported claimable
// later: a held claim until its lease runs out, a failed attempt until its
// delay passes, and never for an input already claimable or an empty key.
func TestReadyIn(t *testing.T) {
	ctx := context.Background()
	const lease = time.Minute
	open := func(t *testing.T) commandbus.Bus {
		t.Helper()
		return memory.Open(memory.WithLeaseDuration(lease))
	}
	submit := func(t *testing.T, bus commandbus.Bus) {
		t.Helper()
		if _, err := Submit(ctx, bus, "c", "i1", state.InputItem{ID: "i1", Type: state.InputTask}); err != nil {
			t.Fatalf("submit: %v", err)
		}
	}
	claim := func(t *testing.T, bus commandbus.Bus) commandbus.Task {
		t.Helper()
		task, err := bus.(commandbus.KeyClaimer).ClaimKey(ctx, Queue, "c", "holder")
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return task
	}

	t.Run("an empty key has nothing to wait for", func(t *testing.T) {
		if _, ok, err := ReadyIn(ctx, open(t), "c", time.Now()); err != nil || ok {
			t.Fatalf("ok=%v err=%v, want neither", ok, err)
		}
	})
	t.Run("a claimable input has nothing to wait for", func(t *testing.T) {
		bus := open(t)
		submit(t, bus)
		if _, ok, err := ReadyIn(ctx, bus, "c", time.Now()); err != nil || ok {
			t.Fatalf("ok=%v err=%v, want neither", ok, err)
		}
	})
	t.Run("a held claim is ready when its lease runs out", func(t *testing.T) {
		bus := open(t)
		submit(t, bus)
		claim(t, bus)
		wait, ok, err := ReadyIn(ctx, bus, "c", time.Now())
		if err != nil || !ok || wait <= 0 || wait > lease {
			t.Fatalf("wait=%v ok=%v err=%v, want a wait within the %v lease", wait, ok, err, lease)
		}
	})
	t.Run("a lapsed lease has nothing left to wait for", func(t *testing.T) {
		bus := open(t)
		submit(t, bus)
		claim(t, bus)
		if _, ok, err := ReadyIn(ctx, bus, "c", time.Now().Add(2*lease)); err != nil || ok {
			t.Fatalf("ok=%v err=%v, want neither", ok, err)
		}
	})
	t.Run("a failed attempt is ready when its delay passes", func(t *testing.T) {
		bus := open(t)
		submit(t, bus)
		task := claim(t, bus)
		if err := bus.Fail(ctx, task.UID, task.Lease.Token, commandbus.CodeUnavailable, "retry later"); err != nil {
			t.Fatalf("fail: %v", err)
		}
		wait, ok, err := ReadyIn(ctx, bus, "c", time.Now())
		if err != nil || !ok || wait <= 0 {
			t.Fatalf("wait=%v ok=%v err=%v, want a delay still to pass", wait, ok, err)
		}
	})
	t.Run("a bus that cannot list a key schedules nothing", func(t *testing.T) {
		if _, ok, err := ReadyIn(ctx, struct{ commandbus.Bus }{open(t)}, "c", time.Now()); err != nil || ok {
			t.Fatalf("ok=%v err=%v, want neither", ok, err)
		}
	})
	t.Run("a listing failure is reported", func(t *testing.T) {
		if _, _, err := ReadyIn(ctx, listKeyFailingBus{open(t)}, "c", time.Now()); !errors.Is(err, errConvinputBoom) {
			t.Fatalf("err=%v, want the bus failure", err)
		}
	})
}
