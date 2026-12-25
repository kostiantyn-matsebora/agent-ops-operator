// AllocateName against a real API server: the collision lookup, a genuine
// concurrent-creator race, and exhausting the bounded retry.
package integration

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/namewords"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// newBareConversation is the minimum Conversation AllocateName can create:
// ProfileRef is the one required spec field, and Name is left for
// AllocateName itself to set.
func newBareConversation() *state.ConversationRecord {
	return &state.ConversationRecord{ProfileRef: "stub"}
}

// bareConversationObject is the same minimum as a stored object, for the test
// that plants a conversation AllocateName's own listing cannot see.
func bareConversationObject() *agentopsv1alpha1.Conversation {
	conv := &agentopsv1alpha1.Conversation{}
	conv.Namespace = ns
	conv.Spec = agentopsv1alpha1.ConversationSpec{
		ProfileRef: agentopsv1alpha1.ObjectRef{Name: "stub"},
	}
	return conv
}

func TestAllocateNameFirstAllocationHasNoSuffix(t *testing.T) {
	created, err := namewords.AllocateName(context.Background(), stores.Conversations, "alert", "allocate-first-abc", newBareConversation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, created.Name) })
	if created.Name != "alert-allocate-first-abc" {
		t.Errorf("name = %q, want the bare base name", created.Name)
	}
	if created.ID == "" {
		t.Errorf("ID is empty, want the backend-minted identity")
	}
}

func TestAllocateNameRecurringBaseGetsTheNextNumber(t *testing.T) {
	ctx := context.Background()
	const kind, words = "alert", "allocate-recur-abc"

	first, err := namewords.AllocateName(ctx, stores.Conversations, kind, words, newBareConversation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, first.Name) })
	if first.Name != "alert-allocate-recur-abc" {
		t.Errorf("first = %q", first.Name)
	}

	second, err := namewords.AllocateName(ctx, stores.Conversations, kind, words, newBareConversation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, second.Name) })
	if second.Name != "alert-allocate-recur-abc-2" {
		t.Errorf("second = %q", second.Name)
	}

	third, err := namewords.AllocateName(ctx, stores.Conversations, kind, words, newBareConversation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, third.Name) })
	if third.Name != "alert-allocate-recur-abc-3" {
		t.Errorf("third = %q", third.Name)
	}
	if first.ID == "" || second.ID == "" || third.ID == "" {
		t.Errorf("ID is empty on one of first=%q second=%q third=%q, want every one backend-minted", first.ID, second.ID, third.ID)
	}
	if first.ID == second.ID || second.ID == third.ID || first.ID == third.ID {
		t.Errorf("two of first=%q second=%q third=%q share an ID, want each distinct", first.ID, second.ID, third.ID)
	}
}

// TestAllocateNameRetriesAGenuineCreateConflict races several concurrent
// creators for the SAME base name — the one retry case design.md describes
// as legitimate — and expects every one of them to land on a distinct name
// (base, base-2, base-3, ...) with no error, never a random fallback.
//
// n=10 reproduces the exact concurrency TestReplicasThreeDeliversEvery-
// ConsoleThreadInParallel (test/system) measured live exhausting the
// original MaxAllocateAttempts=5: ten creators racing one base, every
// loser's List seeing the same stale snapshot as every other loser, so
// they recomputed the identical "next free" slot and collided again on the
// very next attempt. This pins the fix (20 attempts, jittered backoff)
// against the scenario that broke it.
func TestAllocateNameRetriesAGenuineCreateConflict(t *testing.T) {
	ctx := context.Background()
	const kind, words = "member", "allocate-race-abc"
	const n = 10

	var wg sync.WaitGroup
	names := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			created, err := namewords.AllocateName(ctx, stores.Conversations, kind, words, newBareConversation())
			names[i], errs[i] = created.Name, err
		}(i)
	}
	wg.Wait()

	base := kind + "-" + words
	want := map[string]bool{base: true}
	for i := 2; i <= n; i++ {
		want[fmt.Sprintf("%s-%d", base, i)] = true
	}
	seen := map[string]bool{}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
		if seen[names[i]] {
			t.Fatalf("name %q allocated twice", names[i])
		}
		seen[names[i]] = true
		name := names[i]
		t.Cleanup(func() { cleanupConversation(t, name) })
		if !want[names[i]] {
			t.Errorf("unexpected name %q", names[i])
		}
	}
	if len(seen) != n {
		t.Errorf("got %d distinct names, want %d", len(seen), n)
	}
}

// TestAllocateNameExhaustsRetriesOnPersistentConflict simulates a conflict
// AllocateName's own List can never see clearing: a raw conversation
// already sits at the exact bare base name, with no name-base label, so
// every list-then-create attempt recomputes the same name and the same
// Create fails. Exhausting the bound returns the last conflict error,
// naming the base — never a random or hash-derived fallback.
func TestAllocateNameExhaustsRetriesOnPersistentConflict(t *testing.T) {
	ctx := context.Background()
	const kind, words = "member", "allocate-exhaust-abc"
	base := kind + "-" + words

	blocker := bareConversationObject()
	blocker.Name = base
	if err := k8sClient.Create(ctx, blocker); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = k8sClient.Delete(ctx, blocker) })

	_, err := namewords.AllocateName(ctx, stores.Conversations, kind, words, newBareConversation())
	if err == nil {
		t.Fatal("want an error, got nil")
	}
	if !errors.Is(err, state.ErrAlreadyExists) {
		t.Errorf("want the store's AlreadyExists error, got %v", err)
	}
	if !strings.Contains(err.Error(), base) {
		t.Errorf("error %q does not name the base %q", err, base)
	}
}
