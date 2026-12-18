package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	commandbusnats "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/nats"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// attemptCeiling is the in.conversation family's attempt ceiling, the same 5
// the other input queues declare.
const attemptCeiling = 5

// quickRetries is the default inventory with the input family's backoff
// shortened, so five attempts do not wait out thirty-second delays. The
// ceiling itself is left as declared: that is what the test pins.
func quickRetries() []commandbus.Declaration {
	inv := commandbus.DefaultInventory()
	for i := range inv {
		if inv[i].Queue == convinput.Queue {
			inv[i].Policy.Backoff = commandbus.Backoff{Min: 20 * time.Millisecond, Max: 100 * time.Millisecond}
		}
	}
	return inv
}

// TestAnInputThatTimesOutOnEveryAttemptDeadLettersAfterTheFifth is task 5.4,
// over HTTP against the real NATS bus: a consumer claims the input through
// GET /work and reports it failed through POST /work/failed on every attempt.
// The input comes back with a growing attempt number, dead-letters after the
// fifth, every attempt is a failed run on the conversation, the person is told
// once, and the conversation stays open.
func TestAnInputThatTimesOutOnEveryAttemptDeadLettersAfterTheFifth(t *testing.T) {
	h := startChain(t, stateNats, commandbusnats.WithInventory(quickRetries()))
	mkProfile(t, "prof-ceiling")
	mkChannel(t, "chan-ceiling", "tg-ceiling")
	const name = "ceiling-conv"
	if _, _, err := stores.Conversations.Create(context.Background(), state.Key(name), state.ConversationRecord{
		Name: name, ProfileRef: "prof-ceiling", ChannelRefs: []string{"chan-ceiling"},
		Threads: []state.ThreadBinding{{Channel: "chan-ceiling", ThreadID: "42"}},
	}); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	submitItem(t, h.srv, name, agentopsv1alpha1.InputItem{ID: "ceiling-1", Type: agentopsv1alpha1.InputTask, Payload: "an input that never finishes"})

	// The same pod asks again each time: a timed-out run leaves its pod alive.
	pod := &corev1.Pod{}
	pod.Name = "ceiling-pod"
	var seen []string
	for attempt := 1; attempt <= attemptCeiling; attempt++ {
		conv := h.get(name)
		unit := h.claim(conv, pod)
		if !strings.Contains(unit.PromptText, "an input that never finishes") {
			t.Fatalf("attempt %d must hand out the same input, got %q", attempt, unit.PromptText)
		}
		if rec := h.failed(conv, pod, unit, "timeout"); rec.Code != 200 {
			t.Fatalf("attempt %d: POST /work/failed: %d %s", attempt, rec.Code, rec.Body.String())
		}
		seen = append(seen, fmt.Sprintf("timed out, attempt %d of %d", attempt, attemptCeiling))
		h.assertAttemptRecorded(name, seen)
	}

	h.assertInputDeadLettered(name)
	h.assertOneNotice(name)
	if got := h.get(name); got.Phase == state.PhaseClosed {
		t.Fatal("the conversation must stay open so a reply can run again")
	}
	if got := h.get(name); got.Inflight != nil {
		t.Fatalf("a dead input must leave no run inflight: %+v", got.Inflight)
	}
}

// assertAttemptRecorded waits for the conversation to hold one failed run for
// each text, in attempt order.
func (h *chainHarness) assertAttemptRecorded(conv string, texts []string) {
	h.t.Helper()
	h.eventually(fmt.Sprintf("%d failed attempt runs recorded on %s", len(texts), conv), func() bool {
		runs, err := stores.Runs.List(context.Background(), state.Key(conv))
		if err != nil {
			return false
		}
		have := map[string]bool{}
		for i := range runs {
			if runs[i].Status == "failed" {
				have[runs[i].Result] = true
			}
		}
		for _, text := range texts {
			if !have[text] {
				return false
			}
		}
		return true
	})
}

// assertInputDeadLettered checks the bus gave up on the input after the last
// attempt, and recorded the final failed run beside the five attempts.
func (h *chainHarness) assertInputDeadLettered(conv string) {
	h.t.Helper()
	h.eventually("the input to be dead-lettered", func() bool {
		dead, err := convinput.Dead(context.Background(), h.bus, conv)
		return err == nil && len(dead) == 1 && dead[0].Attempt == attemptCeiling
	})
	runs, err := stores.Runs.List(context.Background(), state.Key(conv))
	if err != nil {
		h.t.Fatal(err)
	}
	finals := 0
	for i := range runs {
		if runs[i].Result == fmt.Sprintf("not run: timed out on every one of %d attempts", attemptCeiling) {
			finals++
		}
	}
	if len(runs) != attemptCeiling+1 || finals != 1 {
		h.t.Fatalf("want %d attempt runs and one final run, got %d runs (%d final): %+v", attemptCeiling, len(runs), finals, runs)
	}
	if waiting, _ := convinput.Waiting(context.Background(), h.bus, conv); len(waiting) != 0 {
		h.t.Fatalf("a dead input must not be offered again: %+v", waiting)
	}
}

// noticesFor counts the "could not be processed" notices queued for the
// attempt test's channel.
func (h *chainHarness) noticesFor() int {
	h.t.Helper()
	waiting, err := h.bus.Peek(context.Background(), commandbus.OutQueue("chan-ceiling"), 50)
	if err != nil {
		h.t.Fatal(err)
	}
	notices := 0
	for i := range waiting {
		if strings.Contains(string(waiting[i].Payload), "could not be processed") {
			notices++
		}
	}
	return notices
}

// assertOneNotice checks the bound channel was told, and then told exactly
// once however many reconcile passes follow: the count is watched for a while
// after the notice appears, since a repeat pass is what would add a second.
func (h *chainHarness) assertOneNotice(conv string) {
	h.t.Helper()
	h.eventually("a notice for "+conv, func() bool { return h.noticesFor() >= 1 })
	for until := time.Now().Add(settleWatch); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
		if n := h.noticesFor(); n != 1 {
			h.t.Fatalf("want exactly one notice for %s, got %d", conv, n)
		}
	}
}

// settleWatch is how long the notice count is watched after the first notice.
const settleWatch = 2 * time.Second
