//go:build system

package system

// channel-output-only tasks.md 10.3 — the command credential, against the
// REAL deployed manager: commandAuth (internal/httpapi/server.go) is a unit
// fact in isolation, but only a real cluster proves the chart actually wires
// FOUR DISTINCT secrets into one real pod's env and that the real binary's
// constant-time comparisons actually keep them apart end to end, over the
// real chart-rendered Service this harness forwards to.
//
// NOT exercised here: an "unconfigured install" (COMMAND_TOKEN absent).
// command-auth.yaml's own three-source resolution (explicit, existing
// Secret, generated) is gated on `agentops.clusterConnected` precisely so
// that a render WITH real cluster access — which is every render this pack
// ever does — can never leave the Secret missing: it mints one rather than
// render nothing. There is no chart knob that reaches an unset COMMAND_TOKEN
// on a connected install, so this tier has nothing to drive short of hand-
// editing the shared Deployment's env directly and racing every other full-
// tier lane's own use of the command surface for cleanup
// (client.go's deleteStored). That branch (503, errCommandAuthUnset) is a
// unit fact instead — asserted directly against an in-memory Server with no
// CommandToken set.
//
// Every helper this file needs (postCommand/postCommandClose/.../
// postCommandDelete, postCommandAs, waitTaskSettled, acceptedWire) is reused
// from commandsurface_test.go / async_e2e_test.go, never redefined.

import (
	"context"
	"fmt"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// 10.3.a The command credential closes, reopens and deletes a real
// conversation through /command/*, end to end.
func TestCommandTokenClosesReopensAndDeletesAConversation(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	auth := bearerPrefix + e.Values.AdapterToken

	fp := "e2e-command-lifecycle-" + stamp
	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute)

	closeCode, closeAccepted := postCommandClose(t, e, conv.Name)
	if closeCode != 202 || len(closeAccepted.TaskIDs) != 1 {
		t.Fatalf("closing through the command credential: %d %+v", closeCode, closeAccepted)
	}
	waitTaskSettled(t, e, auth, closeAccepted.TaskIDs[0], 2*time.Minute)
	waitFor(t, "the conversation closed", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.Status.Phase == agentopsv1alpha1.ConversationClosed, err
	})

	reopenCode, reopenAccepted := postCommandReopen(t, e, conv.Name)
	if reopenCode != 202 || len(reopenAccepted.TaskIDs) != 1 {
		t.Fatalf("reopening through the command credential: %d %+v", reopenCode, reopenAccepted)
	}
	waitTaskSettled(t, e, auth, reopenAccepted.TaskIDs[0], 2*time.Minute)
	waitFor(t, "the conversation reopened", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.Status.Phase != agentopsv1alpha1.ConversationClosed, err
	})

	// Delete never closes as a side effect (command.go's handleCommandDelete):
	// a Live, not-yet-Closed target is refused 409, so deleting after the
	// reopen above closes it again first.
	//
	// This close-after-reopen step caught a real production bug: the three
	// CommandID constructions in command.go (close/reopen/reset-context) used
	// only conv.Name+conv.ID, which is stable across a reopen (terminology.md:
	// a reopen is the SAME life of the name, not a new one), so a second close
	// collided with commandbus's dedup window for the first close and never
	// ran. Fixed by folding conv.Reopens into each CommandID, the same pattern
	// internal/chat/ops.go already uses for its own op ids — this call now
	// proves the fix rather than documenting the bug.
	closeAgainCode, closeAgainAccepted := postCommandClose(t, e, conv.Name)
	if closeAgainCode != 202 || len(closeAgainAccepted.TaskIDs) != 1 {
		t.Fatalf("closing again through the command credential: %d %+v", closeAgainCode, closeAgainAccepted)
	}
	waitTaskSettled(t, e, auth, closeAgainAccepted.TaskIDs[0], 2*time.Minute)
	waitFor(t, "the conversation closed again", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.Status.Phase == agentopsv1alpha1.ConversationClosed, err
	})

	deleteCode, deleteAccepted := postCommandDelete(t, e, conv.Name)
	if deleteCode != 202 || len(deleteAccepted.TaskIDs) != 1 {
		t.Fatalf("deleting through the command credential: %d %+v", deleteCode, deleteAccepted)
	}
	waitTaskSettled(t, e, auth, deleteAccepted.TaskIDs[0], 2*time.Minute)
	waitFor(t, "the conversation deleted", 2*time.Minute, func() (bool, error) {
		_, err := e.K.Conversation(ctx, conv.Name)
		return apierrors.IsNotFound(err), nil
	})
}

// 10.3.b Every credential that is NOT the command token is refused on
// /command/*, including no credential at all — commandAuth (design D-a)
// isolates this surface from the other three on purpose: a caller scoped to
// one must reach nothing of another's.
func TestCommandAuthRefusesEveryOtherCredential(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	fp := "e2e-command-auth-refused-" + stamp
	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() {
		_ = e.K.deleteStored(context.Background(), []string{conv.Name})
	})

	path := "/command/conversations/" + conv.Name + "/close"
	cases := map[string]string{
		"the adapter token":       bearerPrefix + e.Values.AdapterToken,
		"the control-plane token": bearerPrefix + e.Values.ControlPlaneToken,
		"the state-read token":    bearerPrefix + e.Values.StateReadToken,
		"no credential at all":    "",
	}
	for name, bearer := range cases {
		code, out := postCommandAs(t, e, path, bearer, map[string]any{"actor": commandActor})
		if code != 401 {
			t.Errorf("%s must be refused 401 on /command/*, got %d %s", name, code, out)
		}
	}

	// And the conversation never moved: every case above was refused before
	// ever reaching the command.
	final, err := e.K.Conversation(ctx, conv.Name)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatalf("a refused close must never have run, but the conversation is Closed")
	}
}

// 10.3.c The console gains NO Kubernetes RBAC grant from the command
// surface: commandAuth is a flat HTTP credential, never a ServiceAccount
// binding, so the console's own SA must still be refused every verb on
// conversations.agentops.dev — exactly as TestRBACAsEnforced (substrate_test.go)
// already pins for the manager's own account, extended here to prove the
// command surface added nothing to the OTHER side.
func TestCommandSurfaceGrantsTheConsoleNoNewRBAC(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	for _, verb := range []string{"get", "list", "watch", "create", "update", "patch", "delete"} {
		ok, err := e.K.Can(ctx, "agentops-adapter-console", verb, "agentops.dev", "conversations", ConversationsNamespace)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			t.Errorf("the console must still NOT be allowed to %s conversations.agentops.dev — the command credential is manager-side only", verb)
		}
	}
}
