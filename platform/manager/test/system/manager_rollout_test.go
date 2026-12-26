//go:build system

package system

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// 13.3 (manager-modulith) — the pack's rollout from the previous released
// manager image to this tree's, and back.
//
// What only a real cluster decides: the record a module-moved manager keeps is
// the record the previous release already reads (design: "no stored state
// changes shape, so an older manager reads what a newer one wrote"), so a
// conversation open at the moment the manager is replaced — in either
// direction — keeps running and keeps its history.
//
// The previous release is pulled from the registry as the image the chart's own
// default names (ghcr.io/.../agentops-manager at the tag the last release
// published), flattened to the node's platform and imported like every other
// pack image. A registry that cannot be reached skips the lane with that reason
// rather than rolling to an image that is not the release.
//
// THE ROLL DOWN HAPPENS WITH THE CONVERSATION IDLE. An input claimed on the
// convoy queue is invisible to a manager that predates the queue, and
// conversation-inputs-on-convoy-queues (design, Migration) names the release
// before it as no supported rollback target for those: a run in flight across
// the downward roll finishes, but the older manager records no input for it and
// the queue still holds the claim. The roll up carries a run in flight, which
// the new manager's sweep and dual read are written to keep.
const (
	previousManagerRepo = "ghcr.io/kostiantyn-matsebora/agentops-manager"
	previousManagerTag  = "0.69.0"
	previousLocalTag    = "previous"
	rolloutHoldSeconds  = 150
	// hostPlatform is the architecture every pack image is built for.
	hostPlatform = "linux/amd64"
)

func TestManagerRolloutFromPreviousReleaseAndBackKeepsConversations(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)

	previous := importPreviousManager(t, ctx, e)

	fp := "e2e-rollout-" + stamp
	e.PostTask(t, SourceTasks, fp, "echo rollout-first-"+stamp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() {
		_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: conv.Name}})
	})
	e.WaitRun(t, conv.Name, 1, 3*time.Minute)
	waitFor(t, "the console thread to carry a real id", 5*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.ThreadFor(SourceConsole) != nil, err
	})

	// Registered before the first roll: the install returns to this tree's
	// image even when an assertion below fails.
	t.Cleanup(func() {
		if err := e.UpgradeManager(context.Background()); err != nil {
			t.Errorf("restoring this tree's manager: %v", err)
		}
	})

	// This tree -> the previous release, the conversation idle across it.
	rollManagerTo(t, ctx, e, previous)
	onPrevious := "rollout-on-previous-" + stamp
	if code, out := e.ConsoleSend(t, conv.Name, "echo "+onPrevious); code/100 != 2 {
		t.Fatalf("a conversation the previous release inherited refused a new input: %d %s", code, out)
	}
	awaitRunsSucceeded(t, e, conv.Name, 2, onPrevious)

	// The previous release -> this tree, a run in flight across it: the input
	// sits on the earlier release's own record and the new manager's sweep moves
	// it onto the queue, so the run is neither lost nor run twice.
	heldUp := "rollout-held-up-" + stamp
	sendHeld(t, e, conv.Name, heldUp)
	rollManagerTo(t, ctx, e, "")
	awaitRunsSucceeded(t, e, conv.Name, 3, heldUp)
	onCurrent := "rollout-on-current-" + stamp
	if code, out := e.ConsoleSend(t, conv.Name, "echo "+onCurrent); code/100 != 2 {
		t.Fatalf("a conversation rolled forward again refused a new input: %d %s", code, out)
	}
	c := awaitRunsSucceeded(t, e, conv.Name, 4, onCurrent)

	// Every record read by both images is the same record: no run lost, none
	// twice, in the order sent.
	for i, marker := range []string{"rollout-first-" + stamp, onPrevious, heldUp, onCurrent} {
		if got := timesRan(c, marker); got != 1 {
			t.Errorf("input %d (%s) ran %d times across both rollouts, want once", i, marker, got)
		}
	}
	if got := len(c.Status.Runs); got != 4 {
		t.Errorf("%d runs recorded across both rollouts, want 4", got)
	}
}

// importPreviousManager pulls the previous release's manager image, flattens it
// to one platform under a name the install's values can address, and imports it into the node.
// It returns the local reference.
func importPreviousManager(t *testing.T, ctx context.Context, e *Env) string {
	t.Helper()
	remote := previousManagerRepo + ":" + previousManagerTag
	local := "agentops-manager:" + previousLocalTag
	if out, err := exec.CommandContext(ctx, lookPath("docker"), "pull", "--platform", hostPlatform, remote).CombinedOutput(); err != nil {
		t.Skipf("the previous release's manager image %s is not reachable, the rollout cannot run against the release: %v\n%s", remote, err, out)
	}
	// The release is a multi-arch index; k3d's import saves the image whole and
	// cannot when the other architectures' layers were never pulled. Building
	// FROM the one platform leaves exactly the release's own layers as a
	// single-platform image, the shape every other pack image has.
	build := exec.CommandContext(ctx, lookPath("docker"), "build", "-t", local, "-")
	build.Stdin = strings.NewReader("FROM --platform=" + hostPlatform + " " + remote + "\n")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("flattening %s to %s: %v\n%s", remote, hostPlatform, err, out)
	}
	if err := e.Cluster.Import(ctx, local); err != nil {
		t.Fatalf("importing %s: %v", local, err)
	}
	return local
}

// rollManagerTo rolls the manager to the given local image reference, or back
// to this tree's own when it is empty, and waits for the install to be ready.
func rollManagerTo(t *testing.T, ctx context.Context, e *Env, image string) {
	t.Helper()
	var set []string
	if image != "" {
		repo, tag, _ := strings.Cut(image, ":")
		set = []string{"image.repository=" + repo, "image.tag=" + tag}
	}
	t.Logf("%s: rolling the manager to %q", time.Now().Format(time.TimeOnly), image)
	if err := e.UpgradeManager(ctx, set...); err != nil {
		t.Fatalf("rolling the manager to %q: %v", image, err)
	}
	awaitManagerLeader(t, ctx, e)
}

// awaitManagerLeader waits until the leader-election Lease names a manager pod
// that is running now. A rollout is ready before its replacement holds the
// Lease, and an input a replica accepts in that window is not yet reconciled by
// anyone; the lane is about what the two images do with a record, not about
// that window.
func awaitManagerLeader(t *testing.T, ctx context.Context, e *Env) {
	t.Helper()
	waitFor(t, "a running manager pod to hold the leader Lease", 3*time.Minute, func() (bool, error) {
		holder, err := e.Cluster.Kubectl(ctx, "-n", Namespace, "get", "lease", "agentops-manager.agentops.dev", "-o", "jsonpath={.spec.holderIdentity}")
		pod, _, _ := strings.Cut(strings.TrimSpace(holder), "_")
		if err != nil || pod == "" {
			return false, nil
		}
		phase, err := e.Cluster.Kubectl(ctx, "-n", Namespace, "get", "pod", pod, "-o", "jsonpath={.status.phase}/{.metadata.deletionTimestamp}")
		return err == nil && phase == "Running/", nil
	})
}

// sendHeld sends one input whose run holds long enough to be inflight while the
// manager is replaced, and waits until it is.
func sendHeld(t *testing.T, e *Env, conv, marker string) {
	t.Helper()
	if code, out := e.ConsoleSend(t, conv, fmt.Sprintf("hold %d %s", rolloutHoldSeconds, marker)); code/100 != 2 {
		t.Fatalf("send %s: %d %s", marker, code, out)
	}
	waitFor(t, "the held run to be inflight", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(context.Background(), conv)
		return err == nil && c.Status.Inflight != nil, err
	})
}

// awaitRunsSucceeded waits for the conversation's history to reach n runs, the
// last of which succeeded having run marker, and returns it.
func awaitRunsSucceeded(t *testing.T, e *Env, conv string, n int, marker string) *agentopsv1alpha1.Conversation {
	t.Helper()
	c := e.WaitRun(t, conv, n, 8*time.Minute)
	// A held run reports how long it held, not the marker, so the marker is
	// read off the input the run consumed; an echo carries it in the result too.
	if run := c.Status.Runs[len(c.Status.Runs)-1]; run.Status != "succeeded" || timesRan(c, marker) != 1 {
		t.Fatalf("the run carrying %s: want succeeded having consumed it once, got %+v", marker, run)
	}
	return c
}
