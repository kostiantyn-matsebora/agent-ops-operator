// The Coordinator-owner reach class (coordinator-owner-reach, design D-A/D-B)
// against a REAL API server: the coordinatorRef-resolution walk and the
// widened close bound, exercised over an actual causedBy chain the schema
// round-trips — the behaviour `internal/chat`'s fake-client tests cannot
// prove on their own.
package integration

import (
	"context"
	"encoding/json"
	"testing"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/cmd/manager/httpapi"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
)

// mkMember creates a plain capabilityRef-shaped member: causedBy set, no
// coordinatorRef of its own — the self-heal reaper's exact shape. parentID
// is the parent's own UID: CausedBy.Parent holds the parent's ID, not its
// Name (conversation-identity Decision 6), and the mirrored label carries
// exactly what the field does.
func mkMember(t *testing.T, name, profile, parentID, entry string) *agentopsv1alpha1.Conversation {
	t.Helper()
	m := &agentopsv1alpha1.Conversation{}
	m.Name, m.Namespace = name, ns
	m.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: profile}
	m.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: parentID, Entry: entry}
	m.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: parentID}
	if err := k8sClient.Create(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestCoordinateOpenRootsAuthenticatesAPlainMemberOverTheRealAPI is the
// reaper's own case end to end: a plain member with no coordinatorRef of its
// own authenticates against a token derived from the Coordinator its
// ANCESTOR ROOT names, resolved by walking a REAL causedBy chain.
func TestCoordinateOpenRootsAuthenticatesAPlainMemberOverTheRealAPI(t *testing.T) {
	mkProfile(t, "prof-oproots-co")
	mkCoordinator(t, "co-oproots", nil, nil, "prof-oproots-co", nil)
	reconcileCoordinator(t, "co-oproots")

	root := &agentopsv1alpha1.Conversation{}
	root.Name, root.Namespace = "co-oproots-root", ns
	root.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-oproots-co"}
	root.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-oproots"}
	if err := k8sClient.Create(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	reaper := mkMember(t, "co-oproots-reaper", "prof-oproots-co", string(root.UID), "reaper")

	sibling := &agentopsv1alpha1.Conversation{}
	sibling.Name, sibling.Namespace = "co-oproots-incident", ns
	sibling.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-oproots-co"}
	sibling.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-oproots"}
	if err := k8sClient.Create(context.Background(), sibling); err != nil {
		t.Fatal(err)
	}

	srv := apiServer()
	token := channelsdomain.DeriveCoordinatorToken(srv.AdapterToken, "co-oproots", reaper.Name)
	rec := postCoordinateReq(t, srv, "/coordinate/open-roots", token, map[string]any{"conversation": string(reaper.UID)})
	if rec.Code != 200 {
		t.Fatalf("open-roots: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Roots []map[string]any `json:"roots"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Roots) != 1 || out.Roots[0]["name"] != sibling.Name {
		t.Fatalf("want only the sibling root (the caller's own ancestor root excluded), got %+v", out.Roots)
	}
}

// TestCoordinateCloseWidenedBoundOverTheRealAPI: the reaper closes a sibling
// root it did not directly cause, through the widened close bound, and is
// refused when it tries to reach its own ancestor root or a member.
func TestCoordinateCloseWidenedBoundOverTheRealAPI(t *testing.T) {
	mkProfile(t, "prof-wclose-co")
	mkCoordinator(t, "co-wclose", nil, nil, "prof-wclose-co", nil)
	reconcileCoordinator(t, "co-wclose")

	root := &agentopsv1alpha1.Conversation{}
	root.Name, root.Namespace = "co-wclose-root", ns
	root.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-wclose-co"}
	root.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-wclose"}
	if err := k8sClient.Create(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	reaper := mkMember(t, "co-wclose-reaper", "prof-wclose-co", string(root.UID), "reaper")

	sibling := &agentopsv1alpha1.Conversation{}
	sibling.Name, sibling.Namespace = "co-wclose-incident", ns
	sibling.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-wclose-co"}
	sibling.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-wclose"}
	// An alert, not a person's own request — isHumanInitiated must report
	// false for the widened bound to close it.
	sibling.Spec.Signal = &agentopsv1alpha1.SignalProvenance{
		SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"},
		Labels:    map[string]string{"alertname": "KubeJobFailed"},
	}
	if err := k8sClient.Create(context.Background(), sibling); err != nil {
		t.Fatal(err)
	}
	// A SEPARATE sibling root, left open, whose own member is the target of
	// the "never reach a member" assertion below — closing `sibling` itself
	// cascades to ITS OWN members, which would otherwise close this one as a
	// side effect and invalidate the assertion.
	secondSibling := &agentopsv1alpha1.Conversation{}
	secondSibling.Name, secondSibling.Namespace = "co-wclose-incident-2", ns
	secondSibling.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-wclose-co"}
	secondSibling.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-wclose"}
	if err := k8sClient.Create(context.Background(), secondSibling); err != nil {
		t.Fatal(err)
	}
	siblingMember := mkMember(t, "co-wclose-incident-member", "prof-wclose-co", string(secondSibling.UID), "endpoint-check")

	srv := apiServer()
	token := channelsdomain.DeriveCoordinatorToken(srv.AdapterToken, "co-wclose", reaper.Name)

	// The reaper closes the sibling root it did not directly cause.
	rec := postCoordinateReq(t, srv, "/coordinate/close", token,
		map[string]any{"conversation": string(reaper.UID), "target": sibling.Name, "reason": "resolved by the reaper"})
	if rec.Code != 200 {
		t.Fatalf("close sibling root: %d %s", rec.Code, rec.Body.String())
	}
	// async-command-bus: /coordinate/close only ACCEPTS synchronously now;
	// the close itself runs inside the "conv" queue's own task
	// (taskCloseCoordinated).
	drainConvTasks(t)
	if got := getConv(t, sibling.Name); got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("the sibling root must close, got %s", got.Status.Phase)
	}

	// Refused: the reaper's own ancestor root, even named directly.
	//
	// async-command-bus (design D-6/D-9): CloseCoordinated's own widened-scope
	// check is no longer cheap enough to answer inline (closeCascadeRequests'
	// own doc comment), so it is deferred into taskCloseCoordinated — the
	// accept step itself cannot refuse on this, and replies 200 like any
	// other close. The refusal now surfaces on the TASK (forbidden, terminal,
	// never retried).
	recOwn := postCoordinateReq(t, srv, "/coordinate/close", token,
		map[string]any{"conversation": string(reaper.UID), "target": root.Name, "reason": "trying to close my own root"})
	if recOwn.Code != 200 {
		t.Fatalf("close accept must still succeed synchronously, got %d %s", recOwn.Code, recOwn.Body.String())
	}
	ownTaskIDs := acceptedTaskIDs(t, recOwn)
	drainConvTasks(t)
	assertLastTaskForbidden(t, srv, ownTaskIDs)
	if got := getConv(t, root.Name); got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("the reaper must never close its own ancestor root")
	}

	// Refused: a member, even one within the caller's own Coordinator's tree.
	recMember := postCoordinateReq(t, srv, "/coordinate/close", token,
		map[string]any{"conversation": string(reaper.UID), "target": siblingMember.Name, "reason": "trying to reach a member"})
	if recMember.Code != 200 {
		t.Fatalf("close accept must still succeed synchronously, got %d %s", recMember.Code, recMember.Body.String())
	}
	memberTaskIDs := acceptedTaskIDs(t, recMember)
	drainConvTasks(t)
	assertLastTaskForbidden(t, srv, memberTaskIDs)
	if got := getConv(t, siblingMember.Name); got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("a member must never be reached by the widened bound")
	}
}

// assertLastTaskForbidden reads back the LAST task of a close's own taskIDs
// (closeCascadeRequests appends the top-level request last, after every
// cascade-member task — conversationtask.CloseMemberRequests' own doc comment) and
// requires it to have gone dead as command.CodeForbidden — the widened-
// scope refusal, now recorded on the task rather than in the HTTP response.
func assertLastTaskForbidden(t *testing.T, srv *httpapi.Server, taskIDs []string) {
	t.Helper()
	if len(taskIDs) == 0 {
		t.Fatal("close must enqueue at least one task")
	}
	task, err := srv.Transport.GetTask(context.Background(), taskIDs[len(taskIDs)-1])
	if err != nil {
		t.Fatalf("get close task: %v", err)
	}
	if task.State != command.StateDead || task.Code != command.CodeForbidden {
		t.Fatalf("want a forbidden, dead task, got state=%q code=%q detail=%q", task.State, task.Code, task.Detail)
	}
}
