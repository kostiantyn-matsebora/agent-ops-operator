package conformance

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// watchWithItemsFailed is the failure format the WatchWithItems cases share.
const watchWithItemsFailed = "WatchWithItems: %v"

func testWatchWithItems[P, T any](t *testing.T, o AppendedOpen[P, T], fx AppendedFixture[P, T]) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := createParent(t, o, fx, "watch-with-items")
	events, err := o.Items.WatchWithItems(ctx, "")
	if err != nil {
		t.Fatalf(watchWithItemsFailed, err)
	}
	if err := o.Items.Append(ctx, key, fx.NewItem(itemOne)); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("WatchWithItems closed before carrying the append")
			}
			if ev.Type == state.EventPut && ev.Key == key && len(ev.Record.Items) >= 1 {
				return
			}
		case <-deadline:
			t.Fatal("never observed a put carrying the appended item")
		}
	}
}

// WatchWithItems is the parent's feed (store.go): a change to the parent alone
// — a close, a read mark, a phase — must reach it, not only a change to an
// item. A backend watching only the items missed exactly these, and a consumer
// showed a conversation closed in the store as still open for ever.
func testWatchWithItemsParentOnly[P, T any](t *testing.T, o AppendedOpen[P, T], fx AppendedFixture[P, T]) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := createParent(t, o, fx, "watch-parent-only")
	events, err := o.Items.WatchWithItems(ctx, "")
	if err != nil {
		t.Fatalf(watchWithItemsFailed, err)
	}
	editParent(t, o, fx, key)

	deadline := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("WatchWithItems closed before carrying the parent write")
			}
			if ev.Type == state.EventPut && ev.Key == key && fx.ParentChanged(ev.Record.Record) {
				return
			}
		case <-deadline:
			t.Fatal("never observed a put for a write that changed the parent and no item")
		}
	}
}

// A feed resumed from an event's own Resume continues strictly after it: the
// event it was resumed from is not delivered again, and a write made after
// the disconnect is. The resume is whatever the backend minted, opaque here.
func testWatchWithItemsResume[P, T any](t *testing.T, o AppendedOpen[P, T], fx AppendedFixture[P, T]) { //nolint:cyclop,gocognit // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := createParent(t, o, fx, "watch-resume")
	first, err := o.Items.WatchWithItems(ctx, "")
	if err != nil {
		t.Fatalf(watchWithItemsFailed, err)
	}
	if err = o.Items.Append(ctx, key, fx.NewItem(itemOne)); err != nil {
		t.Fatal(err)
	}
	var resume state.Revision
	deadline := time.After(10 * time.Second)
	for resume == "" {
		select {
		case ev, ok := <-first:
			if !ok {
				t.Fatal("feed closed before delivering the append")
			}
			if ev.Type == state.EventPut && ev.Key == key {
				resume = ev.Resume
			}
		case <-deadline:
			t.Fatal("never observed the append")
		}
	}
	cancel()

	// The parent changes while no feed is open; a resumed feed must carry it.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	editParent(t, o, fx, key)
	second, err := o.Items.WatchWithItems(ctx2, resume)
	if err != nil {
		t.Fatalf("resume from %q: %v", resume, err)
	}
	deadline = time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-second:
			if !ok {
				t.Fatal("resumed feed closed before delivering the write made while disconnected")
			}
			if ev.Type == state.EventPut && ev.Key == key && fx.ParentChanged(ev.Record.Record) {
				return
			}
		case <-deadline:
			t.Fatal("a resumed feed never delivered the parent write made after the resume point")
		}
	}
}

func editParent[P, T any](t *testing.T, o AppendedOpen[P, T], fx AppendedFixture[P, T], key state.Key) {
	t.Helper()
	if _, err := state.Mutate(context.Background(), o.Parent, key, func(p *P) error {
		fx.EditParent(p)
		return nil
	}); err != nil {
		t.Fatalf("edit the parent: %v", err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

// testWatchWithItemsResumesFromAListedRevision is the reader's whole recovery
// path: list, keep the revision the listing gave, open a feed from it. A
// backend that mints a different token for a feed than for a listing refuses
// every resume, and the reader relists for ever.
func testWatchWithItemsResumesFromList[P, T any](t *testing.T, o AppendedOpen[P, T], fx AppendedFixture[P, T]) { //nolint:cyclop,gocognit // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key := createParent(t, o, fx, "resume-from-list")
	if err := o.Items.Append(ctx, key, fx.NewItem(itemOne)); err != nil {
		t.Fatal(err)
	}
	var listed state.Revision
	eventually(t, "the listing carries the parent", func() bool {
		all, err := o.Items.ListWithItems(ctx, fx.AllIndex, fx.AllValue)
		if err != nil || len(all) == 0 {
			return false
		}
		listed = all[0].Revision
		return true
	})
	feed, err := o.Items.WatchWithItems(ctx, listed)
	if err != nil {
		t.Fatalf("a feed opened from the revision a listing returned (%q) was refused: %v", listed, err)
	}
	if err := o.Items.Append(ctx, key, fx.NewItem("after-list")); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case ev, ok := <-feed:
			if !ok {
				t.Fatal("the feed closed instead of delivering the change made after the listing")
			}
			if ev.Type == state.EventPut && ev.Key == key && len(ev.Record.Items) == 2 {
				return
			}
		case <-ctx.Done():
			t.Fatal("the change made after the listing never arrived")
		}
	}
}
