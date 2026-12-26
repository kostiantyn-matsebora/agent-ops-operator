package entrylog

import (
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

func (h *harness) submitTo(queue command.Queue, cmd, key string) command.Task {
	h.t.Helper()
	sub, err := h.log.PlanSubmit(command.SubmitRequest{Queue: queue, CommandID: command.CommandID(cmd), Key: command.Key(key)}, h.now)
	if err != nil {
		h.t.Fatalf("PlanSubmit: %v", err)
	}
	h.apply(sub.Append)
	return sub.Task
}

func TestPlanClaimKeyOffersOnlyTheKeysTask(t *testing.T) {
	h := newHarness(t)
	h.submit("older-other", "other")
	mine := h.submit("mine", "mine")
	h.submit("mine-2", "mine")

	plans := h.log.PlanClaimKey("conv", "mine", "h", h.now, time.Minute)
	if len(plans) != 1 || plans[0].Task.UID != mine.UID {
		t.Fatalf("PlanClaimKey = %+v, want only the key's first task %s", plans, mine.UID)
	}
	if got := h.log.PlanClaimKey("conv", "nobody", "h", h.now, time.Minute); len(got) != 0 {
		t.Fatalf("PlanClaimKey of a key with no task = %+v, want none", got)
	}
}

func TestPurgeRemovesTheKeyWithNoDedupMarkAndLeavesOtherKeys(t *testing.T) {
	h := newHarness(t)
	gone := h.submit("c1", "k")
	kept := h.submit("c2", "other")
	claimed := h.log.PlanClaimKey("conv", "k", "h", h.now, time.Minute)
	h.apply(claimed[0].Append)

	uids := h.log.Purge("conv", "k")
	if len(uids) != 1 || uids[0] != gone.UID {
		t.Fatalf("Purge removed %v, want only %s", uids, gone.UID)
	}
	if _, ok := h.log.Task(gone.UID, h.now); ok {
		t.Fatalf("a purged task is still in the read model")
	}
	if _, ok := h.log.Task(kept.UID, h.now); !ok {
		t.Fatalf("another key's task was purged")
	}
	// No success was recorded, so the command id suppresses nothing.
	if again := h.submit("c1", "k"); again.UID == gone.UID || again.State != command.StateQueued {
		t.Fatalf("a resubmit after a purge = %+v, want a fresh queued task", again)
	}
	if got := h.log.Purge("conv", "k-none"); len(got) != 0 {
		t.Fatalf("Purge of an empty key removed %v", got)
	}
}

func TestNeverDropRetriesEveryFailureAndEveryLapse(t *testing.T) {
	h := newHarness(t)
	task := h.submitTo(command.QueueConversationInput, "c1", "conv-a")
	for attempt := 1; attempt <= 8; attempt++ {
		plans := h.log.PlanClaim(command.QueueConversationInput, "h", h.now, time.Minute)
		if len(plans) == 0 {
			t.Fatalf("attempt %d: nothing to claim, the task was dropped", attempt)
		}
		h.apply(plans[0].Append)
		// A code no other queue retries, then a lapse, alternately.
		if attempt%2 == 1 {
			f, err := h.log.PlanFail(task.UID, plans[0].Task.Lease.Token, command.CodeForbidden, "no", h.now)
			if err != nil {
				t.Fatal(err)
			}
			h.apply(f.Append)
		} else {
			h.now = h.now.Add(command.InputAckWait + time.Second)
		}
		h.now = h.now.Add(time.Minute)
		if got := h.task(task.UID); got.State == command.StateDead || got.State == command.StateExpired {
			t.Fatalf("attempt %d left the input %v", attempt, got.State)
		}
	}
}

func TestRetries(t *testing.T) {
	bounded := command.Policy{}
	handover := command.Policy{DeliveryTTL: time.Minute}
	never := command.Policy{NeverDrop: true}
	cases := []struct {
		name string
		p    command.Policy
		code command.ErrorCode
		att  int
		max  int
		want bool
	}{
		{"retryable with attempts left", bounded, command.CodeConflict, 1, 5, true},
		{"retryable, attempts spent", bounded, command.CodeConflict, 5, 5, false},
		{"not retryable", bounded, command.CodeForbidden, 1, 5, false},
		{"hand-over never retries", handover, command.CodeConflict, 1, 5, false},
		{"hand-over wins over never-drop", command.Policy{NeverDrop: true, DeliveryTTL: time.Minute}, command.CodeConflict, 1, 5, false},
		{"never-drop, attempts spent", never, command.CodeConflict, 99, 0, true},
		{"never-drop, not retryable", never, command.CodeForbidden, 99, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Retries(c.p, c.code, c.att, c.max); got != c.want {
				t.Errorf("Retries = %v, want %v", got, c.want)
			}
		})
	}
}
