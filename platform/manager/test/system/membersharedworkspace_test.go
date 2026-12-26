//go:build system

// member-shared-workspace, tasks 10.1-10.2: what only a REAL cluster adds to
// the owner-resolution and claim-forcing rules already pinned at the unit
// tier (internal/runtimes/handler/runtimepod's membersharedworkspace_test.go) and envtest
// (internal/controller's coordinator readiness cases, internal/chat's
// resolveWorkspaceSharing cases, internal/controller/close_workspace_sharing_test.go)
// — a REAL kubelet mounting the SAME PersistentVolumeClaim subPath into TWO
// different pods (the owner's and a sharing member's), on a workspace claim
// declared ReadWriteMany, and a REAL close tearing down only pods/ConfigMaps
// while the claim itself survives.
//
// The stub runtime's `write`/`read` directives (test/stubruntime) stand in
// for an editor, exactly as multi-repo-workspace's own workspace_test.go
// uses them — this package holds no shell to exec a `cat` with.
package system

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// sharedWorkspacePVC pre-creates a PersistentVolumeClaim declared
// ReadWriteMany in the conversations namespace and waits for it to bind —
// `member-workspace-sharing`'s own forced-claim rule needs ONE claim two
// pods mount at once, which this pack's own release-wide default
// (install.go, ReadWriteOnce — k3d's single node, single-provisioner
// limitation) does not exercise. `PersistenceBinding.ClaimName` mounts a
// claim that ALREADY EXISTS and creates nothing, so the object has to be
// made here, the same way namespace_migration_test.go pre-creates a carried
// claim.
//
// k3d's only StorageClass (rancher.io/local-path) is WaitForFirstConsumer:
// a dynamically-provisioned PVC stays Pending until a pod that mounts it is
// scheduled, which never happens if the test waits for Bound before any
// pod exists. So this binds EXPLICITLY instead of dynamically: a hostPath
// PersistentVolume (ReadWriteMany is unenforced for hostPath — the kubelet
// never checks it, single node — but declaring it RWX is what the claim
// bound to it then reports) is created first, and the PVC names it via
// `VolumeName`, which the control plane binds immediately regardless of
// VolumeBindingMode, same as namespace_migration_test.go's rebindContextPV.
func sharedWorkspacePVC(t *testing.T, e *Env, name string) string {
	t.Helper()
	ctx := context.Background()
	emptySC := ""
	pv := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-pv"},
		Spec: corev1.PersistentVolumeSpec{
			Capacity:    corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("256Mi")},
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			// Retain, not Delete: hostPath has no deleter plugin to race
			// against, and cleanup below deletes both objects itself.
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			StorageClassName:              emptySC,
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				HostPath: &corev1.HostPathVolumeSource{
					Path: "/tmp/" + name,
					Type: func() *corev1.HostPathType { ty := corev1.HostPathDirectoryOrCreate; return &ty }(),
				},
			},
		},
	}
	if err := e.K.Create(ctx, pv); err != nil {
		t.Fatalf("creating the shared workspace PV %s: %v", pv.Name, err)
	}
	t.Cleanup(func() { _ = e.K.Delete(context.Background(), pv) })

	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			VolumeName:       pv.Name,
			StorageClassName: &emptySC,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("256Mi")},
			},
		},
	}
	mustCreateIn(t, e.K, ConversationsNamespace, pvc)
	waitFor(t, "the shared workspace claim "+name+" to bind", 2*time.Minute, func() (bool, error) {
		var cur corev1.PersistentVolumeClaim
		if err := e.K.Get(context.Background(), types.NamespacedName{Namespace: ConversationsNamespace, Name: name}, &cur); err != nil {
			return false, nil
		}
		return cur.Status.Phase == corev1.ClaimBound, nil
	})
	openWorkspaceClaimPermissions(t, e, name)
	return name
}

// openWorkspaceClaimPermissions makes the hostPath directory behind a
// statically-bound claim (sharedWorkspacePVC) writable by a non-root agent
// container. The kubelet creates a hostPath's `DirectoryOrCreate` target as
// root:root 0755, and — unlike every other volume plugin — never applies a
// pod's `FSGroup` to a hostPath mount (runtimepod's pods all run as uid 1000
// with FSGroup set to match, which is why the dynamically-provisioned
// claims this pack installs by default never hit this: local-path-
// provisioner's own helper pod chmods 0777 as part of provisioning, a step
// nothing does for a claim bound directly to a hand-made PV). A short-lived
// root pod mounting the SAME claim and exiting once it has chmod'd it
// reproduces that same step — a plain `busybox` image, not the stub
// runtime: this is test-fixture plumbing, not a work-contract behaviour the
// double should grow a mode for.
func openWorkspaceClaimPermissions(t *testing.T, e *Env, claim string) {
	t.Helper()
	ctx := context.Background()
	podName := "e2e-chmod-" + claim
	root := int64(0)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: podName},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser: &root, RunAsGroup: &root,
			},
			Containers: []corev1.Container{{
				Name:         "chmod",
				Image:        "busybox:1.36",
				Command:      []string{"chmod", "-R", "0777", "/vol"},
				VolumeMounts: []corev1.VolumeMount{{Name: "vol", MountPath: "/vol"}},
			}},
			Volumes: []corev1.Volume{{
				Name: "vol",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
				},
			}},
		},
	}
	mustCreateIn(t, e.K, ConversationsNamespace, pod)
	waitFor(t, "the chmod pod for "+claim+" to finish", 1*time.Minute, func() (bool, error) {
		var cur corev1.Pod
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: podName}, &cur); err != nil {
			return false, nil
		}
		if cur.Status.Phase == corev1.PodFailed {
			return false, fmt.Errorf("chmod pod failed: %+v", cur.Status)
		}
		return cur.Status.Phase == corev1.PodSucceeded, nil
	})
}

// longTTLStubRuntime is an AgentRuntime naming this pack's own stub image
// (never the chart's ghcr default), with an idle TTL long enough that a
// member's pod does not self-evict between this lane's own sends — the
// chart-wide default (install.go, idleTtlMinutes: 1) would otherwise race a
// restart this lane triggers on purpose against one the runtime's own idle
// clock triggers by accident.
func longTTLStubRuntime(name string) *agentopsv1alpha1.AgentRuntime {
	rt := &agentopsv1alpha1.AgentRuntime{ObjectMeta: metav1.ObjectMeta{Name: name}}
	rt.Spec.Image = "agentops-test-stub-runtime:e2e"
	rt.Spec.ContextStorage = agentopsv1alpha1.ContextOnVolume
	rt.Spec.IdleTTLMinutes = 5
	return rt
}

// sharedWorkspaceFixture stands up one Coordinator whose own root forces the
// workspace claim wsClaim (design D3: the root must itself resolve a
// workspace claim before any entry may share it) and one `agents[]` entry,
// "shared-member", declaring `workspace: shared` — so a member invoked
// through it mounts the ROOT's claim and subPath, never its own. Returns the
// Coordinator and source names.
func sharedWorkspaceFixture(t *testing.T, e *Env, suffix string) (coordName, srcName string) {
	t.Helper()
	ctx := context.Background()
	rtName := "e2e-share-rt-" + suffix
	domainCap := "e2e-share-domain-" + suffix
	coordName = "e2e-share-co-" + suffix
	srcName = "e2e-share-src-" + suffix
	wsClaim := sharedWorkspacePVC(t, e, "e2e-share-ws-"+suffix)

	mustCreate(t, e.K, longTTLStubRuntime(rtName))

	domainCapObj := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: domainCap}}
	domainCapObj.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: ProfileStub}
	domainCapObj.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: rtName}
	mustCreate(t, e.K, domainCapObj)

	mustCreate(t, e.K, source(srcName, "e2e", nil))
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name:          "shared-member",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
		Description:   "shares the owner's own workspace tree, never its own",
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}
	co := coordinatorObjWithChannels(coordName, ProfileStub, []string{srcName}, []string{ChannelConsole},
		[]agentopsv1alpha1.CoordinatorAgentEntry{entry})
	co.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: rtName}
	co.Spec.Persistence = &agentopsv1alpha1.PipelinePersistence{
		Workspace: &agentopsv1alpha1.PersistenceBinding{ClaimName: wsClaim},
	}
	mustCreate(t, e.K, co)
	if err := waitCoordinatorReady(ctx, e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	return coordName, srcName
}

// 10.1 A member declaring `workspace: shared` mounts its owner's claim and
// subPath — a file either one writes is visible to the other, on a REAL
// ReadWriteMany claim two real pods mount at once (member-workspace-sharing:
// "a member shares its parent's tree"). The member's own record also names
// the owner, readable through the state surface (`Sharing is visible on the
// conversation`).
func TestCoordinatorMemberSharesOwnersWorkspaceTreeBothWays(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, srcName := sharedWorkspaceFixture(t, e, "rw-"+stamp)

	ownerContent := "owner-wrote-" + stamp
	fp := "e2e-share-rw-root-" + stamp
	e.PostTask(t, srcName, fp, "write owner.txt "+ownerContent)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	root = e.WaitRun(t, root.Name, 1, 3*time.Minute)
	if run := root.Status.Runs[0]; run.Status != "succeeded" || run.Result != "[stub] wrote owner.txt" {
		t.Fatalf("the owner's own write must succeed: %+v", run)
	}

	member := e.invokeMember(t, coordName, root.Name, "shared-member", "read owner.txt")
	memberConv := e.waitForConversation(t, member, time.Minute)
	if memberConv.Spec.WorkspaceOwnerID != string(root.UID) {
		t.Fatalf("the member must record the root as its workspace owner, got %q want %q",
			memberConv.Spec.WorkspaceOwnerID, root.UID)
	}
	memberConv = e.WaitRun(t, member, 1, 3*time.Minute)
	want := "[stub] read owner.txt content=[" + ownerContent + "]"
	if run := memberConv.Status.Runs[0]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("the member must see the owner's file on its very FIRST run, with no clone or sync of its own: %+v", run)
	}

	// The member writes back. invoke on the SAME entry from the SAME caller
	// ATTACHES to the live member rather than opening a second one
	// (coordination-loop's own attach rule) — asserted here because a second,
	// distinct member would trivially "share" nothing and this test would
	// pass for the wrong reason.
	memberContent := "member-wrote-" + stamp
	attached := e.invokeMember(t, coordName, root.Name, "shared-member", "write member.txt "+memberContent)
	if attached != member {
		t.Fatalf("a second invoke of the same entry must attach to the live member %q, got a different one %q", member, attached)
	}
	memberConv = e.WaitRun(t, member, 2, 3*time.Minute)
	if run := memberConv.Status.Runs[1]; run.Status != "succeeded" || run.Result != "[stub] wrote member.txt" {
		t.Fatalf("the member's own write must succeed: %+v", run)
	}

	assertOwnerReadsMemberWrite(t, e, root.Name, memberContent)
}

// assertOwnerReadsMemberWrite has the owner read the member's write back,
// over its own console thread (coordinatorObjWithChannels binds it at
// creation).
func assertOwnerReadsMemberWrite(t *testing.T, e *Env, rootName, memberContent string) {
	t.Helper()
	ctx := context.Background()
	waitFor(t, "the root's console thread bound", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, rootName)
		return err == nil && len(c.Status.Threads) >= 1, err
	})
	if code, out := e.ConsoleSend(t, rootName, "read member.txt"); code/100 != 2 {
		t.Fatalf("console send: %d %s", code, out)
	}
	// A coordinator-rooted conversation's run COUNT is not predictable here:
	// every one of the root's own turns that ends without invoke/escalate/
	// close gets an automatic "move-per-turn" nudge re-run of its own
	// (coordinator_test.go's own lanes pin this separately), and each
	// member run's completion is ALSO delivered back onto the root as a
	// run of its own (conversation_controller.go's deliverMemberResults) —
	// so this polls for the wanted CONTENT directly rather than any run
	// count or position.
	wantBack := "[stub] read member.txt content=[" + memberContent + "]"
	waitFor(t, "the owner's console-triggered read of the member's write", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, rootName)
		if err != nil {
			return false, err
		}
		for _, r := range c.Status.Runs {
			if r.FinishedAt != nil && r.Result == wantBack {
				return r.Status == "succeeded", nil
			}
		}
		return false, fmt.Errorf("not seen yet among runs: %+v", c.Status.Runs)
	})
}

// 10.2a A member restart keeps the shared tree: deleting the member's
// runtime pod outright and re-dispatching to the (reconciler-replaced) pod
// still reads back what either side wrote — the claim's data lives on the
// PVC, never the pod.
func TestCoordinatorMemberRestartKeepsTheSharedTree(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, srcName := sharedWorkspaceFixture(t, e, "restart-"+stamp)

	content := "restart-content-" + stamp
	fp := "e2e-share-restart-root-" + stamp
	e.PostTask(t, srcName, fp, "write owner.txt "+content)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	e.WaitRun(t, root.Name, 1, 3*time.Minute)

	member := e.invokeMember(t, coordName, root.Name, "shared-member", "read owner.txt")
	e.WaitRun(t, member, 1, 3*time.Minute)

	memberPodName := types.NamespacedName{Namespace: ConversationsNamespace, Name: kernel.PodName(member)}
	var podA corev1.Pod
	if err := e.K.Get(ctx, memberPodName, &podA); err != nil {
		t.Fatalf("the member's runtime pod must exist: %v", err)
	}
	if err := e.K.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ConversationsNamespace, Name: podA.Name}}); err != nil {
		t.Fatalf("deleting the member's runtime pod: %v", err)
	}
	waitFor(t, "the deleted member pod to be gone", 2*time.Minute, func() (bool, error) {
		var p corev1.Pod
		err := e.K.Get(ctx, memberPodName, &p)
		return err != nil || p.UID != podA.UID, nil
	})

	// A second invoke of the SAME entry attaches to the live member again —
	// still the one and only member, now re-provisioned a replacement pod.
	attached := e.invokeMember(t, coordName, root.Name, "shared-member", "read owner.txt")
	if attached != member {
		t.Fatalf("the re-provisioned conversation must still be the same member %q, got %q", member, attached)
	}
	memberConv := e.WaitRun(t, member, 2, 3*time.Minute)
	want := "[stub] read owner.txt content=[" + content + "]"
	if run := memberConv.Status.Runs[1]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("the shared tree must survive a member restart unchanged: %+v", run)
	}

	var podB corev1.Pod
	if err := e.K.Get(ctx, memberPodName, &podB); err != nil {
		t.Fatalf("the replacement pod must exist: %v", err)
	}
	if podB.UID == podA.UID {
		t.Fatalf("the replacement must be a genuinely new pod object, not the deleted one lingering")
	}
}

// 10.2b Closing the owner tears down only pods/ConfigMaps — never the
// workspace claim a sharing member mounted, which is what makes the
// member's directory survive. Design D8 names this cascade an existing,
// unrelated rule (`closeWithCascade`, coordinator-model): closing a root
// with a live member closes that member FIRST, so this lane closes the
// owner and lets the cascade reach the member too, rather than pretending it
// stays open — what it proves is that BOTH ends of a real, cascading close
// still touch only pods/ConfigMaps, on a real kubelet, and the underlying
// PersistentVolumeClaim is never deleted.
func TestCoordinatorClosingTheOwnerLeavesTheSharedClaimInPlace(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, srcName := sharedWorkspaceFixture(t, e, "close-"+stamp)
	wsClaim := "e2e-share-ws-close-" + stamp

	content := "close-content-" + stamp
	fp := "e2e-share-close-root-" + stamp
	e.PostTask(t, srcName, fp, "write owner.txt "+content)
	root := e.ConversationFor(t, fp, 2*time.Minute)
	e.WaitRun(t, root.Name, 1, 3*time.Minute)

	member := e.invokeMember(t, coordName, root.Name, "shared-member", "read owner.txt")
	memberConv := e.WaitRun(t, member, 1, 3*time.Minute)
	want := "[stub] read owner.txt content=[" + content + "]"
	if run := memberConv.Status.Runs[0]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("the member must see the owner's file before the close: %+v", run)
	}

	memberPodName := types.NamespacedName{Namespace: ConversationsNamespace, Name: kernel.PodName(member)}
	rootPodName := types.NamespacedName{Namespace: ConversationsNamespace, Name: kernel.PodName(root.Name)}

	// "conversation" is the CALLER'S OWN declared identity, which the
	// manager re-derives via conversationByID — it must be the backend-
	// minted ID (metadata.uid on kube), never the reusable Name (same
	// distinction invokeMember already observes). "target" IS the plain
	// Name: handleCoordinateClose passes it straight through to the task
	// as which conversation in the subtree to act on.
	code, out := e.coordinateCall(t, "/coordinate/close", coordinatorToken(e, coordName, root.Name),
		map[string]any{"conversation": string(root.UID), "target": root.Name, "reason": "e2e-share-close"})
	if code != 200 {
		t.Fatalf("closing the owner: %d %v", code, out)
	}

	waitFor(t, "the owner and its cascaded member both Closed", 2*time.Minute, func() (bool, error) {
		r, err := e.K.Conversation(ctx, root.Name)
		if err != nil {
			return false, err
		}
		m, err := e.K.Conversation(ctx, member)
		if err != nil {
			return false, err
		}
		return r.Status.Phase == agentopsv1alpha1.ConversationClosed && m.Status.Phase == agentopsv1alpha1.ConversationClosed, nil
	})
	waitFor(t, "both runtime pods torn down by the real reconciler/kubelet", 2*time.Minute, func() (bool, error) {
		var rootPod, memberPod corev1.Pod
		rootGone := apierrors.IsNotFound(e.K.Get(ctx, rootPodName, &rootPod))
		memberGone := apierrors.IsNotFound(e.K.Get(ctx, memberPodName, &memberPod))
		return rootGone && memberGone, nil
	})

	var pvc corev1.PersistentVolumeClaim
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: wsClaim}, &pvc); err != nil {
		t.Fatalf("the shared workspace claim must survive closing both conversations that mounted it: %v", err)
	}
	if pvc.Status.Phase != corev1.ClaimBound {
		t.Fatalf("the shared workspace claim must remain Bound, got %q", pvc.Status.Phase)
	}
}

// 10.2c A Coordinator with a `shared` entry whose own root resolves no
// workspace claim is Ready=False, naming the entry (member-workspace-sharing
// design D3). This pack's own shared install turns `persistence.workspace`
// ON release-wide (install.go, for multi-repo-workspace's own real-PVC
// lanes), so every Coordinator's root otherwise resolves THAT release
// default claim — there is no declarative way to make one root resolve "no
// claim" while the release default is on (runtimepod.ResolveClaim's own
// chain falls through to it). Disabling it release-wide, for this lane
// alone, and restoring it before returning (the SAME toggle-and-restore
// idiom state_nats_upgrade_test.go already uses) is what makes this provable
// here at all, which is why it is FULL TIER and its own, isolated test.
func TestCoordinatorSharedEntryWithNoWorkspaceClaimIsReadyFalse(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	t.Cleanup(func() {
		if err := e.UpgradeManager(context.Background()); err != nil {
			t.Errorf("restoring the install's release-wide workspace persistence default: %v", err)
		}
	})
	if err := e.UpgradeManager(ctx, "persistence.workspace.enabled=false"); err != nil {
		t.Fatalf("disabling workspace persistence release-wide, to produce a root with no workspace claim: %v", err)
	}

	domainCap := "e2e-share-noclaim-domain-" + stamp
	mustCreate(t, e.K, agentCapability(domainCap, ProfileStub))
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name:          "shared-member",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
		Description:   "wants to share a tree that cannot exist without a workspace claim",
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}
	coordName := "e2e-share-noclaim-" + stamp
	co := coordinatorObj(coordName, ProfileStub, nil, []agentopsv1alpha1.CoordinatorAgentEntry{entry})
	mustCreate(t, e.K, co)

	waitFor(t, "Ready=False naming the shared entry with no resolvable workspace claim", 2*time.Minute, func() (bool, error) {
		var cur agentopsv1alpha1.Coordinator
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: Namespace, Name: coordName}, &cur); err != nil {
			return false, nil
		}
		for _, c := range cur.Status.Conditions {
			if c.Type == "Ready" {
				if c.Status == metav1.ConditionFalse && strings.Contains(c.Message, "shared-member") {
					return true, nil
				}
				return false, fmt.Errorf("Ready condition: %s: %s", c.Reason, c.Message)
			}
		}
		return false, fmt.Errorf("no Ready condition yet")
	})
}
