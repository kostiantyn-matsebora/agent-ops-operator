//go:build system

package system

// Section 8 (multi-repo-workspace, task 8) — what only a live cluster adds
// to the layout rule and the init-container boundary already pinned at the
// unit tier (internal/runtimes/handler/runtimepod, platform/workspace-sync's own suite) and
// envtest (internal/integration/multirepoworkspace_*): a REAL git clone,
// through a REAL init container, into a REAL PVC-backed workspace a REAL
// kubelet mounts — and a REAL pod reap when that init container fails.
//
// The git repositories a clone needs are served from an ordinary in-cluster
// Deployment+Service (startGitFixture, below), never a raw docker-network
// container: nothing in this pack gives a POD a path to the latter (the
// throwaway registry in registry.go is reached only by the test runner
// itself and by containerd on the NODE, neither of which is a pod), and a
// Kubernetes Service is the one reachability path every other fixture here
// already relies on (test/fakebotapi).
//
// The stub runtime holds no shell (distroless/static), so this lane cannot
// `cat`/`test -e` a cloned file from inside the running pod the way the
// real-runtime lane execs into runtimes/claude. It instead uses `write` and
// `read`, two directives added to test/stubruntime for exactly this: a
// result naming a path's content, or that the path is missing — read back
// off the conversation's own `run.Result`, never an exec.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// ---- a throwaway git fixture, served in-cluster ---------------------------

// buildBareRepo creates one bare repository under docroot, holding a single
// commit whose one file is named after the repository (name+".txt", content
// name+" marker\n") — a marker a test can `read` back unambiguously,
// whichever layout path it lands on. The branch is pinned to `main` by
// `symbolic-ref`, not `git init -b`: RepositoryEntry.Ref defaults to `main`
// (`+kubebuilder:default=main`) the moment a RepositoryEntry omits it, and
// that default must actually exist for the clone to succeed regardless of
// this host's own `init.defaultBranch`.
func buildBareRepo(docroot, name string) error {
	work, err := os.MkdirTemp("", "agentops-e2e-gitwork-"+name+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	git := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w\n%s", args, err, out)
		}
		return nil
	}
	if err := git("init", "-q"); err != nil {
		return err
	}
	if err := git("symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, name+".txt"), []byte(name+" marker\n"), 0o644); err != nil {
		return err
	}
	if err := git("add", name+".txt"); err != nil {
		return err
	}
	if err := git("-c", "user.email=e2e@example.invalid", "-c", "user.name=e2e", "commit", "-q", "-m", "initial"); err != nil {
		return err
	}
	bare := filepath.Join(docroot, name+".git")
	cloneCmd := exec.Command("git", "clone", "--bare", "-q", work, bare)
	if out, err := cloneCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git clone --bare: %w\n%s", err, out)
	}
	// The dumb HTTP transport (no smart `git-upload-pack` backend here, just
	// a static file server) discovers refs from this generated file —
	// without it a clone over plain HTTP has nothing to advertise.
	infoCmd := exec.Command("git", "-C", bare, "update-server-info")
	if out, err := infoCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git update-server-info: %w\n%s", err, out)
	}
	return nil
}

// startGitFixture builds one bare repository per name, bakes them into a
// throwaway nginx image (a plain static file server is the whole of what
// git's dumb HTTP transport needs once update-server-info has run), imports
// that image into the cluster's node exactly as images.go imports every
// other one, and runs it as an ordinary Deployment+Service in the
// CONVERSATIONS namespace — reachable by its short Service name from a
// runtime pod's workspace-sync init container, which runs in that same
// namespace. Returns each repository's clone URL, keyed by name.
func startGitFixture(ctx context.Context, t *testing.T, e *Env, names ...string) map[string]string {
	t.Helper()
	stamp := fmt.Sprint(time.Now().UnixNano())
	docroot, err := os.MkdirTemp("", "agentops-e2e-gitfixture-")
	if err != nil {
		t.Fatalf("git fixture scratch dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(docroot) })

	for _, name := range names {
		if err := buildBareRepo(docroot, name); err != nil {
			t.Fatalf("building bare repo %s: %v", name, err)
		}
	}
	dockerfile := filepath.Join(docroot, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte("FROM nginx:alpine\nCOPY . /usr/share/nginx/html\n"), 0o644); err != nil {
		t.Fatalf("writing the git fixture Dockerfile: %v", err)
	}
	tag := "agentops-e2e-gitfixture:" + stamp
	build := exec.CommandContext(ctx, lookPath("docker"), "buildx", "build", "--load", "-f", dockerfile, "-t", tag, docroot)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the git fixture image: %v\n%s", err, out)
	}
	if err := e.Cluster.Import(ctx, tag); err != nil {
		t.Fatalf("importing the git fixture image: %v", err)
	}

	depName := "e2e-gitfixture-" + stamp
	labels := map[string]string{"app": depName}
	one := int32(1)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: depName},
		Spec: appsv1.DeploymentSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  "nginx",
						Image: tag,
						Ports: []corev1.ContainerPort{{ContainerPort: 80}},
					}},
				},
			},
		},
	}
	mustCreateIn(t, e.K, ConversationsNamespace, dep)
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: depName},
		Spec: corev1.ServiceSpec{
			Selector: labels,
			Ports:    []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(80)}},
		},
	}
	mustCreateIn(t, e.K, ConversationsNamespace, svc)
	waitFor(t, "the git fixture deployment "+depName+" to become available", 2*time.Minute, func() (bool, error) {
		var d appsv1.Deployment
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: depName}, &d); err != nil {
			return false, nil
		}
		return d.Status.AvailableReplicas >= 1, nil
	})

	urls := make(map[string]string, len(names))
	for _, name := range names {
		urls[name] = fmt.Sprintf("http://%s/%s.git", depName, name)
	}
	return urls
}

// ---- 8.1: one-repo and two-repo layout, and the credential boundary ------

// workspaceProfile creates an AgentProfile carrying repos, a dedicated
// SignalSource and a Pipeline claiming it, console-bound, on the stub
// runtime (ProfileStub's own agent identity) — and waits for the Pipeline
// to go Ready. name is reused for the Profile, the Source and the Pipeline,
// the same one-string-per-scenario convention runtimelimits_test.go uses.
func workspaceProfile(ctx context.Context, t *testing.T, e *Env, name string, repos []agentopsv1alpha1.RepositoryEntry) *agentopsv1alpha1.Pipeline {
	t.Helper()
	profile := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: name}}
	profile.Spec.Agent = "stub"
	profile.Spec.OutputFormat = agentopsv1alpha1.OutputFormat("none")
	profile.Spec.SystemPrompt = "You are the e2e stub."
	profile.Spec.Repositories = repos
	mustCreate(t, e.K, profile)
	mustCreate(t, e.K, source(name, "e2e", nil))
	p := pipeline(name, name, []string{name}, []string{ChannelConsole})
	mustCreate(t, e.K, p)
	if err := waitPipelineReady(ctx, e.K, name, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	return p
}

// readResult runs one `read <path>` unit on conv (its first unit via
// PostTask's own source, a later one via console) and returns the stub's
// verbatim result line.
func firstReadResult(t *testing.T, e *Env, srcName, fp, path string) (*agentopsv1alpha1.Conversation, string) {
	t.Helper()
	e.PostTask(t, srcName, fp, "read "+path)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	conv = e.WaitRun(t, conv.Name, 1, 4*time.Minute)
	run := conv.Status.Runs[0]
	if run.Status != "succeeded" {
		t.Fatalf("reading %q: run did not succeed: %+v", path, run)
	}
	return conv, run.Result
}

func nextReadResult(t *testing.T, e *Env, conv *agentopsv1alpha1.Conversation, n int, path string) string {
	t.Helper()
	if code, out := e.ConsoleSend(t, conv.Name, "read "+path); code/100 != 2 {
		t.Fatalf("console send: %d %s", code, out)
	}
	conv = e.WaitRun(t, conv.Name, n, 4*time.Minute)
	run := conv.Status.Runs[len(conv.Status.Runs)-1]
	if run.Status != "succeeded" {
		t.Fatalf("reading %q: run did not succeed: %+v", path, run)
	}
	return run.Result
}

// TestWorkspaceOneRepositoryClonesDirectlyIntoWorkspaceRoot pins the sole
// repository half of design D3's layout rule: with exactly one entry, the
// clone lands AT /workspace, never under a /workspace/<name>/ subdirectory.
func TestWorkspaceOneRepositoryClonesDirectlyIntoWorkspaceRoot(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-solo-" + stamp

	urls := startGitFixture(ctx, t, e, "solo")
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "solo", URL: urls["solo"]},
	})

	_, result := firstReadResult(t, e, name, "e2e-ws-solo-run-"+stamp, "solo.txt")
	if result != "[stub] read solo.txt content=[solo marker\n]" {
		t.Fatalf("a sole repository must clone directly into /workspace: %q", result)
	}
}

// TestWorkspaceOneRepositoryNeverNestsUnderItsOwnName is the negative half
// of the same rule: the one-entry case's name is inert (adapters.md/
// multi-repo-workspace's own "no /workspace/<name> alias for it"), so a
// subdirectory named after it must not exist at all.
func TestWorkspaceOneRepositoryNeverNestsUnderItsOwnName(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-solonest-" + stamp

	urls := startGitFixture(ctx, t, e, "solo")
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "solo", URL: urls["solo"]},
	})

	_, result := firstReadResult(t, e, name, "e2e-ws-solonest-run-"+stamp, "solo/solo.txt")
	if result != "[stub] read solo/solo.txt missing" {
		t.Fatalf("a sole repository's name must never become a subdirectory: %q", result)
	}
}

// TestWorkspaceTwoRepositoriesLandAtNamedSubdirectories pins the
// two-or-more half of design D3: each repository lands side by side at
// /workspace/<name>/, keyed by RepositoryEntry.Name. The two reads run as
// two units on the SAME pod — one through the originating task, one
// through console — rather than two separate conversations, so one clone
// proves both paths.
func TestWorkspaceTwoRepositoriesLandAtNamedSubdirectories(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-multi-" + stamp

	urls := startGitFixture(ctx, t, e, "alpha", "beta")
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "alpha", URL: urls["alpha"]},
		{Name: "beta", URL: urls["beta"]},
	})

	conv, first := firstReadResult(t, e, name, "e2e-ws-multi-run-"+stamp, "alpha/alpha.txt")
	if first != "[stub] read alpha/alpha.txt content=[alpha marker\n]" {
		t.Fatalf("the first of two repositories must land at /workspace/alpha: %q", first)
	}
	second := nextReadResult(t, e, conv, 2, "beta/beta.txt")
	if second != "[stub] read beta/beta.txt content=[beta marker\n]" {
		t.Fatalf("the second of two repositories must land at /workspace/beta: %q", second)
	}
}

// TestWorkspaceAgentContainerNeverHoldsARepositoryCredential mirrors, from
// the system tier and on the real running pod's own Kubernetes API object,
// what platform/workspace-sync's own suite proves at the unit tier (task
// 3.6): a credentialed repository's REPO_CRED_<n> (design D5) reaches the
// workspace-sync init container alone — the worker (agent) container, in
// the SAME pod, carries neither the env var nor any volume mount exposing
// the Secret it names.
func TestWorkspaceAgentContainerNeverHoldsARepositoryCredential(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-cred-" + stamp
	secretName := "e2e-ws-cred-secret-" + stamp

	urls := startGitFixture(ctx, t, e, "alpha", "beta")
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName},
		StringData: map[string]string{"token": "e2e-git-token-not-a-secret"}}
	mustCreateIn(t, e.K, ConversationsNamespace, secret)
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "alpha", URL: urls["alpha"]},
		// beta is this list's SECOND entry (zero-based index 1), so its
		// credential must reach the pod as REPO_CRED_1 (design D5: "keyed by
		// position").
		{Name: "beta", URL: urls["beta"], Auth: &agentopsv1alpha1.RepoAuth{
			Type: agentopsv1alpha1.RepoAuthHTTPS, SecretRef: agentopsv1alpha1.ObjectRef{Name: secretName},
		}},
	})

	conv, first := firstReadResult(t, e, name, "e2e-ws-cred-run-"+stamp, "beta/beta.txt")
	if first != "[stub] read beta/beta.txt content=[beta marker\n]" {
		// The git fixture serves every repository PUBLICLY — this lane proves
		// the credential's PLACEMENT in the pod, never that the server
		// enforced it — so an unauthenticated clone succeeding is expected,
		// not a leak.
		t.Fatalf("beta must still clone (the fixture is unauthenticated; this lane checks placement, not enforcement): %q", first)
	}

	pod := runtimePodFor(t, ctx, e, conv)
	init, ok := findPodContainer(pod, workspaceSyncInitContainerName)
	if !ok {
		t.Fatalf("the pod must carry a %s init container: %+v", workspaceSyncInitContainerName, pod.Spec.InitContainers)
	}
	if !containerHasEnvFromSecret(init, "REPO_CRED_1", secretName) {
		t.Fatalf("the init container must read beta's credential as REPO_CRED_1 from %s: %+v", secretName, init.Env)
	}

	worker, ok := findPodContainer(pod, piWorkerContainer)
	if !ok {
		t.Fatalf("the pod must carry a %s container: %+v", piWorkerContainer, pod.Spec.Containers)
	}
	assertContainerHoldsNoCredential(t, pod, worker, secretName)
}

// assertContainerHoldsNoCredential fails when the container carries a
// REPO_CRED env var, bulk-imports the Secret, or mounts a volume of it.
func assertContainerHoldsNoCredential(t *testing.T, pod *corev1.Pod, worker corev1.Container, secretName string) {
	t.Helper()
	for _, ev := range worker.Env {
		if strings.HasPrefix(ev.Name, "REPO_CRED") {
			t.Fatalf("the agent container must never hold a repository credential, found %s", ev.Name)
		}
	}
	for _, ef := range worker.EnvFrom {
		if ef.SecretRef != nil && ef.SecretRef.Name == secretName {
			t.Fatalf("the agent container must never bulk-import the credential Secret %s via envFrom", secretName)
		}
	}
	credVolumes := map[string]bool{}
	for _, v := range pod.Spec.Volumes {
		if v.Secret != nil && v.Secret.SecretName == secretName {
			credVolumes[v.Name] = true
		}
	}
	for _, m := range worker.VolumeMounts {
		if credVolumes[m.Name] {
			t.Fatalf("the agent container must never mount the credential Secret %s (volume %s)", secretName, m.Name)
		}
	}
}

// workspaceSyncInitContainerName mirrors
// internal/runtimes/handler/runtimepod/workspacesync.go's own unexported
// workspaceSyncContainerName — duplicated rather than imported, the same
// reason piWorkerContainer (runtimepi_test.go) duplicates "worker" rather
// than importing an unexported controller constant.
const workspaceSyncInitContainerName = "workspace-sync"

func findPodContainer(pod *corev1.Pod, name string) (corev1.Container, bool) {
	for _, c := range pod.Spec.InitContainers {
		if c.Name == name {
			return c, true
		}
	}
	for _, c := range pod.Spec.Containers {
		if c.Name == name {
			return c, true
		}
	}
	return corev1.Container{}, false
}

// containerHasEnvFromSecret reports whether c carries an env var named
// envName sourced via valueFrom.secretKeyRef from secretName — the shape
// workspaceRepoCredEnv (internal/runtimes/handler/runtimepod/workspacesync.go) builds, never
// a literal value.
func containerHasEnvFromSecret(c corev1.Container, envName, secretName string) bool {
	for _, ev := range c.Env {
		if ev.Name != envName {
			continue
		}
		return ev.ValueFrom != nil && ev.ValueFrom.SecretKeyRef != nil &&
			ev.ValueFrom.SecretKeyRef.Name == secretName
	}
	return false
}

// ---- 8.2: an unreachable repository, and a restart across a real PVC -----

// TestWorkspaceUnreachableRepositoryReapsThePodWithTheKubeletReason pins the
// OTHER half of design D9: an init container's own non-zero exit fails the
// pod OUTRIGHT (RestartPolicy: Never — podspec.go), which
// conversation_controller.go reaps the moment it sees Phase=Failed with the
// agent container never having run, no ten-minute start deadline required.
// The reap records ReasonInitContainerFailed (runtimestart.go) and the
// container's OWN termination message, naming the repository
// (platform/workspace-sync's repoError), on the conversation's
// RuntimeStarted condition.
func TestWorkspaceUnreachableRepositoryReapsThePodWithTheKubeletReason(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-bad-" + stamp

	// `.invalid` is reserved (RFC 2606) to never resolve — a fast, deterministic
	// DNS failure rather than a connection that merely times out.
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "missing", URL: "http://nowhere.invalid/missing.git"},
	})

	fp := "e2e-ws-bad-run-" + stamp
	e.PostTask(t, name, fp, "echo should-never-run")
	conv := e.ConversationFor(t, fp, 2*time.Minute)

	var reason, message string
	waitFor(t, "the RuntimeStarted condition to report InitContainerFailed", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			return false, nil
		}
		for _, cond := range c.Status.Conditions {
			if cond.Type == "RuntimeStarted" {
				reason, message = cond.Reason, cond.Message
				if cond.Reason == "InitContainerFailed" {
					return true, nil
				}
			}
		}
		return false, nil
	})
	if reason != "InitContainerFailed" {
		t.Fatalf("got RuntimeStarted reason %q, want InitContainerFailed (last message: %q)", reason, message)
	}
	if !strings.Contains(message, "missing") {
		t.Fatalf("the kubelet's own message must name the failing repository %q: %q", "missing", message)
	}

	// The run itself must never have started: the agent container never ran.
	if len(conv.Status.Runs) != 0 {
		t.Fatalf("a conversation whose init container failed must report no runs: %+v", conv.Status.Runs)
	}
}

// TestWorkspaceRestartKeepsUncommittedEdits proves 8.2's other half: with
// `persistence.workspace` on — this pack's own install (install.go) turns
// it on release-wide — the workspace PVC's subPath is keyed by the
// conversation's ID, not its pod's name (identity_test.go's own
// assertWorkspaceSubPathsCarryID), so a pod recreated for the SAME
// conversation mounts the SAME tree. An uncommitted file `write`ten into a
// real clone before the pod is deleted is still there, `read` back by its
// replacement.
func TestWorkspaceRestartKeepsUncommittedEdits(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-restart-" + stamp

	urls := startGitFixture(ctx, t, e, "persist")
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "persist", URL: urls["persist"]},
	})

	edit := "edit-" + stamp
	e.PostTask(t, name, "e2e-ws-restart-run-"+stamp, "write scratch.txt "+edit)
	conv := e.ConversationFor(t, "e2e-ws-restart-run-"+stamp, 2*time.Minute)
	conv = e.WaitRun(t, conv.Name, 1, 4*time.Minute)
	if run := conv.Status.Runs[0]; run.Status != "succeeded" || run.Result != "[stub] wrote scratch.txt" {
		t.Fatalf("writing the uncommitted edit: %+v", run)
	}

	podA := runtimePodFor(t, ctx, e, conv)
	// Delete the pod OUTRIGHT, the same restart idiom TestRealRuntime uses:
	// the reconciler re-provisions a replacement for the same conversation
	// once new work arrives, never re-running the completed unit above.
	if err := e.K.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ConversationsNamespace, Name: podA.Name}}); err != nil {
		t.Fatalf("deleting the runtime pod: %v", err)
	}
	waitFor(t, "the deleted pod to be gone", 2*time.Minute, func() (bool, error) {
		var p corev1.Pod
		err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: podA.Name}, &p)
		return err != nil || p.UID != podA.UID, nil
	})

	if code, out := e.ConsoleSend(t, conv.Name, "read scratch.txt"); code/100 != 2 {
		t.Fatalf("console send: %d %s", code, out)
	}
	conv = e.WaitRun(t, conv.Name, 2, 4*time.Minute)
	run := conv.Status.Runs[len(conv.Status.Runs)-1]
	want := "[stub] read scratch.txt content=[" + edit + "]"
	if run.Status != "succeeded" || run.Result != want {
		t.Fatalf("the uncommitted edit must survive the restart: got %+v, want result %q", run, want)
	}

	podB := runtimePodFor(t, ctx, e, conv)
	if podB.UID == podA.UID {
		t.Fatalf("the replacement must be a genuinely new pod object, not the deleted one lingering")
	}
}

// ---- the real-runtime lane: a real agent reading a real multi-repo clone -

// TestRealRuntimeReadsAcrossMultipleRepositories is multi-repo-workspace's
// own real-model lane. Every TestWorkspace* test above proves the PLATFORM
// wires the right files into the right paths with no agent in the loop at
// all (test/stubruntime only echoes back what it is told to read). This
// proves the other half: a REAL agent, given a two-repository profile,
// actually finds and reads a file in EACH clone on its own — not just the
// one path a scripted directive names.
//
// FULL TIER, and SKIPPED without CLAUDE_CODE_OAUTH_TOKEN (requireAgent,
// agent_test.go) — a fork pull request has no secrets, and that is the
// intended access boundary. Reuses agent_test.go's own real-runtime fixture
// shape (agentProfile/setupAgent's pattern, the "e2e" agent, the
// read-scoped agentops-observe toolset) rather than inventing a second one,
// and this lane's own startGitFixture for the repositories, exactly as the
// stub-runtime lanes above do.
func TestRealRuntimeReadsAcrossMultipleRepositories(t *testing.T) {
	e := requireAgent(t)
	ctx := context.Background()
	defer func() { t.Logf("agent-dependent assertions retried %d time(s)", retries) }()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-real-" + stamp

	urls := startGitFixture(ctx, t, e, "alpha", "beta")
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "agentops-claude"},
		StringData: map[string]string{"oauthToken": os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")}}
	if err := ensureIn(ctx, e.K, ConversationsNamespace, secret); err != nil {
		t.Fatal(err)
	}
	profile := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: name}}
	profile.Spec.Agent = "e2e"
	profile.Spec.OutputFormat = agentopsv1alpha1.OutputFormat("none")
	profile.Spec.SystemPrompt = "You are a terse assistant under test. Answer with the requested value and nothing else."
	profile.Spec.MaxTurns = 6
	profile.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{
		{Name: "alpha", URL: urls["alpha"]},
		{Name: "beta", URL: urls["beta"]},
	}
	if err := ensure(ctx, e.K, profile); err != nil {
		t.Fatal(err)
	}
	if err := ensure(ctx, e.K, source(name, "e2e", nil)); err != nil {
		t.Fatal(err)
	}
	p := pipeline(name, name, []string{name}, []string{ChannelConsole})
	p.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: agentRuntime}
	// Read-only, same posture as setupAgent's own real-runtime profile — this
	// lane proves the agent can REACH both repositories, never that it may
	// write to them.
	p.Spec.Toolsets = &agentopsv1alpha1.ToolsetBinding{Refs: []agentopsv1alpha1.ObjectRef{{Name: "agentops-observe"}}}
	if err := ensure(ctx, e.K, p); err != nil {
		t.Fatal(err)
	}
	if err := waitPipelineReady(ctx, e.K, name, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	fp := "e2e-ws-real-run-" + stamp
	e.PostTask(t, name, fp, "Using your Read tool, read the file at the relative path alpha/alpha.txt under your "+
		"current working directory and reply with its exact content and nothing else.")
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	first := e.WaitRun(t, conv.Name, 1, 10*time.Minute)
	if first.Status.Runs[0].Status != "succeeded" {
		t.Fatalf("the first run failed — the deployment is broken, not the agent: %+v", first.Status.Runs[0])
	}
	if answer := first.Status.Runs[0].Result; !strings.Contains(answer, "alpha marker") {
		t.Fatalf("the agent must read alpha's own marker, from the FIRST of two repositories: %q", answer)
	}

	// The second ask is a fresh turn on the SAME conversation, proving the
	// first repository's clone did not exhaust what the agent can reach —
	// beta's own subdirectory, side by side with alpha's, is still there.
	answer := ask(t, e, conv.Name, "Using your Read tool, now read the file at the relative path beta/beta.txt "+
		"under your current working directory and reply with its exact content and nothing else.", 2)
	if !strings.Contains(answer, "beta marker") {
		t.Fatalf("the agent must read beta's own marker, from the SECOND repository: %q", answer)
	}
}
