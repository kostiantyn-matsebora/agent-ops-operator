//go:build system

package system

// console-modular-architecture tasks.md section 14 (14.1-14.3) — what only a
// real cluster decides about the console's two workloads: what a real CNI does
// with the per-edge NetworkPolicies, what the live authorizer grants the
// backend's account, what the kubelet actually mounts into the frontend, and
// whether the frontend's proxy delivers the live stream without holding it
// back. The chart's render tests and envtest run no kubelet, no CNI and no
// authorizer, so none of this is decided anywhere else.
//
// THE PACK'S INSTALL carries both console images now (install.go) — the
// retired single `console.image` is gone — and components.sh already lists
// `console-backend` and `console-frontend`, which images.go builds.
//
// The backend image is distroless and the frontend (nginx) is not, but neither
// is a place to run wget from. The network lane therefore probes from a busybox
// pod that carries EXACTLY the labels of the pod it stands in for — read off
// the live frontend pod, never retyped here — because a NetworkPolicy decides
// by labels alone, so a pod that carries the frontend's labels is admitted or
// refused exactly as the frontend is. A drifted label helper is caught for
// the same reason: the probe copies what the Deployment really rendered.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	consoleName         = "console"
	consoleBackendSA    = "agentops-adapter-" + consoleName
	consoleBackendSvc   = "agentops-adapter-" + consoleName
	consoleFrontendName = "agentops-console-frontend"
	consoleFrontendSvc  = "agentops-console"
	consolePort         = 8080
	managerSvc          = "agentops-manager"
	managerPort         = 8080
	probeImage          = "busybox:1.36"
	adapterLabel        = "agentops.dev/adapter"
	nameLabel           = "app.kubernetes.io/name"
	// probeWait bounds a single wget; a policy DROP times out, so it is also
	// how long every negative assertion costs.
	probeWait    = "4"
	strayNS      = "e2e-console-stray"
	sseResync    = "resync"
	sseMessage   = "message"
	sseConv      = "conversation"
	msgKindLocal = "local"
)

// ---------------------------------------------------------------- 14.1 ----

// 14.1 In a cluster that enforces NetworkPolicies, the console backend admits
// the frontend alone and the manager does not admit the frontend at all.
//
// Invasive to the shared install (rolls the manager, as
// TestSplitNetworkPolicyEnforcedRuntimePodAcceptsNoIngress does) — FULL TIER
// ONLY, cleanup registered BEFORE the risky upgrade (gotchas.md).
func TestConsoleNetworkPoliciesIsolateTheBackendAndKeepTheFrontendOffTheManager(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()

	t.Cleanup(func() {
		if err := e.UpgradeManager(context.Background()); err != nil {
			t.Errorf("restoring the install with the NetworkPolicy back off: %v", err)
		}
	})
	if err := e.UpgradeManager(ctx, "global.agentops.networkPolicy.enabled=true"); err != nil {
		t.Fatalf("enabling the NetworkPolicy: %v", err)
	}
	if err := e.K.WaitDeploymentAvailable(ctx, consoleFrontendName, 3*time.Minute); err != nil {
		t.Fatalf("the frontend must be Available: %v", err)
	}
	// The upgrade rolls the manager and the backend (a Recreate singleton).
	// Wait for BOTH to be Available before probing: a backend probed mid-roll
	// reads "connection refused" for a Service with no endpoints yet, and a
	// manager still down fails every read the console proxies. The split lane
	// waits for the manager the same way.
	if err := e.K.WaitDeploymentAvailable(ctx, "agentops-manager", 3*time.Minute); err != nil {
		t.Fatalf("the manager must be Available after the policy upgrade: %v", err)
	}
	if err := e.K.WaitDeploymentAvailable(ctx, consoleBackendSvc, 3*time.Minute); err != nil {
		t.Fatalf("the console backend must be Available after the policy upgrade: %v", err)
	}

	frontLabels := livePodLabels(t, ctx, e, "app.kubernetes.io/component=console-frontend")
	adapterLabels := livePodLabels(t, ctx, e, nameLabel+"=agentops-adapter,"+adapterLabel+"="+consoleName)
	if frontLabels[nameLabel] != consoleFrontendName {
		t.Fatalf("the frontend pod must carry its own name label, got %v", frontLabels)
	}

	frontProbe := startProbe(t, ctx, e, Namespace, "e2e-console-probe-frontend", frontLabels)
	adapterProbe := startProbe(t, ctx, e, Namespace, "e2e-console-probe-adapter", adapterLabels)
	strayProbe := startProbe(t, ctx, e, Namespace, "e2e-console-probe-stray", map[string]string{"app": "e2e-stray"})
	foreignProbe := startProbe(t, ctx, e, strayNamespace(t, ctx, e), "e2e-console-probe-foreign", map[string]string{"app": "e2e-stray"})

	backendSvc := fmt.Sprintf("http://%s.%s.svc:%d/", consoleBackendSvc, Namespace, consolePort)
	backendPod := podURL(t, ctx, e, adapterLabel+"="+consoleName+","+nameLabel+"=agentops-adapter")
	managerURL := fmt.Sprintf("http://%s.%s.svc:%d/", managerSvc, Namespace, managerPort)

	// The invasive upgrade rolls the manager and re-creates the backend, whose
	// Service endpoints take a moment to settle. Wait for the IN-CLUSTER
	// frontend→backend path to actually work BEFORE judging the blocked cases:
	// a probe fired mid-roll reads "connection refused" for a backend that is
	// merely not up yet, which is not a policy denial. The probe goes through
	// the Service network the policy governs — a port-forward would bypass it
	// and prove nothing. This positive control is the settle signal, the same
	// way the split lane runs a wired flow first.
	waitFor(t, "a frontend-labelled pod to reach the backend after the policy upgrade", 3*time.Minute, func() (bool, error) {
		reached, _ := probe(ctx, e, frontProbe, backendSvc)
		return reached, nil
	})

	t.Run("a pod carrying the frontend's labels reaches the backend", func(t *testing.T) {
		// Retried: the probe pod is newly created, and the policy controller
		// takes a moment to add its IP to the admit set. The real frontend pod,
		// already present when the policy programmed, reaches at once; a fresh
		// probe can read a transient refusal until its IP lands.
		waitFor(t, "a frontend-labelled pod to reach the backend", 2*time.Minute, func() (bool, error) {
			reached, _ := probe(ctx, e, frontProbe, backendSvc)
			return reached, nil
		})
	})
	t.Run("a stray pod of the release namespace does not reach the backend Service", func(t *testing.T) {
		assertBlocked(t, ctx, e, strayProbe, backendSvc)
	})
	t.Run("a stray pod of the release namespace does not reach the backend pod address", func(t *testing.T) {
		assertBlocked(t, ctx, e, strayProbe, backendPod)
	})
	t.Run("a pod of another namespace does not reach the backend", func(t *testing.T) {
		assertBlocked(t, ctx, e, foreignProbe, backendSvc)
	})
	t.Run("another adapter-labelled pod does not reach the backend", func(t *testing.T) {
		// The backend admits the FRONTEND alone, not every adapter — the label a
		// manager rule admits is not the label this policy does.
		assertBlocked(t, ctx, e, adapterProbe, backendSvc)
	})
	t.Run("a pod carrying the adapters' labels reaches the manager, the control", func(t *testing.T) {
		assertReached(t, ctx, e, adapterProbe, managerURL)
	})
	t.Run("a pod carrying the frontend's labels reaches no manager port", func(t *testing.T) {
		assertBlocked(t, ctx, e, frontProbe, managerURL)
	})
	t.Run("the real frontend proxies the API to the backend", func(t *testing.T) {
		// The frontend→backend edge, end to end, through the Service a browser
		// reaches: a JSON answer from the backend's own /api, not the entry page.
		// Retried: the backend is a Recreate singleton the upgrade rolls, and its
		// Service has no endpoints for the gap, which the proxy answers 502.
		var code int
		var out string
		waitFor(t, "GET /api/modules through the frontend", 2*time.Minute, func() (bool, error) {
			code, out = e.do(t, http.MethodGet, e.Front.URL()+"/api/modules", nil, bearerPrefix+e.Values.UIToken)
			return code == http.StatusOK && strings.Contains(out, `"`) && !strings.Contains(strings.ToLower(out), "<html"), nil
		})
		if code != http.StatusOK {
			t.Fatalf("GET /api/modules through the frontend: %d %s", code, out)
		}
	})
	t.Run("the backend still reaches the manager", func(t *testing.T) {
		// A backend that lost the manager would answer nothing of what it reads
		// through /state: the console's own conversation listing is that read.
		var code int
		var out string
		waitFor(t, "listing conversations through the frontend", 2*time.Minute, func() (bool, error) {
			code, out = e.do(t, http.MethodGet, e.Front.URL()+"/api/conversations/", nil, bearerPrefix+e.Values.UIToken)
			return code == http.StatusOK, nil
		})
		if code != http.StatusOK {
			t.Fatalf("listing conversations through the frontend: %d %s", code, out)
		}
	})
}

// livePodLabels returns the labels of the one pod the selector names in the
// release namespace.
func livePodLabels(t *testing.T, ctx context.Context, e *Env, selector string) map[string]string {
	t.Helper()
	pods, err := e.K.Pods(ctx, selector)
	if err != nil || len(pods) == 0 {
		t.Fatalf("no pod for %q: %v", selector, err)
	}
	out := map[string]string{}
	for k, v := range pods[0].Labels {
		out[k] = v
	}
	return out
}

// podURL is the direct address of the one pod the selector names.
func podURL(t *testing.T, ctx context.Context, e *Env, selector string) string {
	t.Helper()
	pods, err := e.K.Pods(ctx, selector)
	if err != nil || len(pods) == 0 || pods[0].Status.PodIP == "" {
		t.Fatalf("no addressable pod for %q: %v", selector, err)
	}
	return fmt.Sprintf("http://%s:%d/", pods[0].Status.PodIP, consolePort)
}

// strayNamespace creates a namespace that is neither control nor
// conversations, removed with the test.
func strayNamespace(t *testing.T, ctx context.Context, e *Env) string {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: strayNS}}
	t.Cleanup(func() { _ = e.K.Delete(context.Background(), ns) })
	if err := e.K.Create(ctx, ns); err != nil && !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("creating the stray namespace: %v", err)
	}
	return strayNS
}

// startProbe runs a busybox pod carrying exactly the given labels, and returns
// once it is Running. Cleanup is registered before the create.
func startProbe(t *testing.T, ctx context.Context, e *Env, namespace, name string, labels map[string]string) *corev1.Pod {
	t.Helper()
	// A probe stands in for a workload by carrying its SELECTOR labels, which
	// are what a NetworkPolicy matches. Copying the live pod's labels verbatim
	// also copies pod-template-hash, and the workload's ReplicaSet then deletes
	// the probe as a pod matching its selector with a foreign hash. Strip the
	// hash (and the statefulset revision) so the probe is nobody's to reclaim.
	probeLabels := map[string]string{}
	for k, v := range labels {
		if k == "pod-template-hash" || k == "controller-revision-hash" || k == "apps.kubernetes.io/pod-index" {
			continue
		}
		probeLabels[k] = v
	}
	grace := int64(0)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: probeLabels},
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: &grace,
			RestartPolicy:                 corev1.RestartPolicyNever,
			Containers: []corev1.Container{{
				Name: "probe", Image: probeImage, Command: []string{"sleep", "3600"},
			}},
		},
	}
	t.Cleanup(func() { _ = e.K.Delete(context.Background(), pod) })
	mustCreateIn(t, e.K, namespace, pod)
	waitFor(t, "probe pod "+name+" to run", 3*time.Minute, func() (bool, error) {
		var cur corev1.Pod
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cur); err != nil {
			return false, err
		}
		return cur.Status.Phase == corev1.PodRunning, nil
	})
	return pod
}

// probe dials url from inside the pod and classifies the outcome: an HTTP
// answer of ANY status means the connection was made, a timeout means a policy
// dropped it.
func probe(ctx context.Context, e *Env, pod *corev1.Pod, url string) (reached bool, detail string) {
	out, err := e.Cluster.Kubectl(ctx, "-n", pod.Namespace, "exec", pod.Name, "--", "wget", "-T", probeWait, "-qO-", url)
	if err == nil {
		return true, out
	}
	detail = strings.ToLower(out + err.Error())
	return strings.Contains(detail, "server returned error") || strings.Contains(detail, "http/1."), detail
}

func assertReached(t *testing.T, ctx context.Context, e *Env, pod *corev1.Pod, url string) {
	t.Helper()
	if reached, detail := probe(ctx, e, pod, url); !reached {
		t.Fatalf("%s/%s must reach %s: %s", pod.Namespace, pod.Name, url, detail)
	}
}

// assertBlocked fails unless the dial was blocked. A dropped SYN times out, a
// rejected one is refused — either reads as the policy having admitted nothing
// (the same pair assertRuntimePodAcceptsNoIngress accepts). A reset or an error
// reading a reply would mean the connection WAS made, and reads as red.
func assertBlocked(t *testing.T, ctx context.Context, e *Env, pod *corev1.Pod, url string) {
	t.Helper()
	reached, detail := probe(ctx, e, pod, url)
	if reached {
		t.Fatalf("%s/%s must NOT reach %s: %s", pod.Namespace, pod.Name, url, detail)
	}
	if !strings.Contains(detail, "timed out") && !strings.Contains(detail, "refused") {
		t.Fatalf("the denial of %s from %s/%s must read as a blocked connection, not another failure: %s", url, pod.Namespace, pod.Name, detail)
	}
}

// ---------------------------------------------------------------- 14.2 ----

// writeVerbs are every verb that changes state.
var writeVerbs = []string{"create", "update", "patch", "delete", "deletecollection"}

// smokeWriteVerbs is the gating tier's representative sample of writeVerbs —
// one verb, exercised against every resource. `delete` is the most
// consequential grant to miss, so it stands for the other four in the smoke
// run; TestConsoleBackendAccountDeniedEveryWriteVerb proves the rest, in the
// full tier.
var smokeWriteVerbs = []string{"delete"}

// readVerbs are every verb that reads.
var readVerbs = []string{"get", "list", "watch"}

// selfSubjectReview names the resources Kubernetes grants every authenticated
// user by default (system:basic-user), not the console's own Role.
var selfSubjectReview = map[string]bool{
	"selfsubjectaccessreviews": true,
	"selfsubjectrulesreviews":  true,
	"selfsubjectreviews":       true,
}

// 14.2 The live authorizer — not the rendered Role, which the chart's render
// tests check — denies the console backend's account every write verb on every
// resource the cluster serves, and secrets entirely; and the frontend pod holds
// no ServiceAccount token.
//
// The gating tier samples ONE representative write verb across every
// resource (smokeWriteVerbs) rather than every verb — the exhaustive sweep
// over all five write verbs took 138s alone (#641), pushing the smoke tier
// past its wall-clock budget for one subtest. The full matrix still runs,
// in the full tier only: TestConsoleBackendAccountDeniedEveryWriteVerb below.
func TestConsoleBackendAccountCannotWriteAndFrontendHoldsNoToken(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()

	t.Run("the backend account is denied a representative write verb on every resource", func(t *testing.T) {
		assertNoWriteAnywhere(t, ctx, e, consoleBackendSA, smokeWriteVerbs)
	})
	t.Run("the backend account is denied secrets entirely", func(t *testing.T) {
		for _, ns := range []string{Namespace, ConversationsNamespace} {
			for _, verb := range append(append([]string{}, readVerbs...), writeVerbs...) {
				ok, err := e.K.Can(ctx, consoleBackendSA, verb, "", "secrets", ns)
				if err != nil {
					t.Fatal(err)
				}
				if ok {
					t.Errorf("%s must NOT be allowed to %s secrets in %s", consoleBackendSA, verb, ns)
				}
			}
		}
	})
	t.Run("the frontend pod mounts no ServiceAccount token", func(t *testing.T) {
		assertFrontendHoldsNoToken(t, ctx, e)
	})
	t.Run("the frontend's account is bound to nothing", func(t *testing.T) {
		pods, err := e.K.Pods(ctx, "app.kubernetes.io/component=console-frontend")
		if err != nil || len(pods) == 0 {
			t.Fatalf("no frontend pod: %v", err)
		}
		sa := pods[0].Spec.ServiceAccountName
		if sa == consoleBackendSA {
			t.Fatalf("the frontend must not run as the backend's account %q", sa)
		}
		for _, r := range []string{"pods", "secrets", "configmaps"} {
			ok, err := e.K.Can(ctx, sa, "get", "", r, Namespace)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				t.Errorf("the frontend's account %q must hold nothing, yet may get %s", sa, r)
			}
		}
	})
}

// assertNoWriteAnywhere asks the authorizer about every verb in verbs on
// every resource and subresource the API server serves — discovered, not
// listed, so a kind a later change adds is covered the day it appears — in
// both namespaces, and on the cluster-scoped ones. Called with
// smokeWriteVerbs in the gating tier and writeVerbs in the full tier.
func assertNoWriteAnywhere(t *testing.T, ctx context.Context, e *Env, sa string, verbs []string) {
	t.Helper()
	lists, err := e.K.Clientset.Discovery().ServerPreferredResources()
	if len(lists) == 0 {
		t.Fatalf("discovery returned nothing: %v", err)
	}
	checked := 0
	for _, list := range lists {
		group := ""
		if i := strings.Index(list.GroupVersion, "/"); i >= 0 {
			group = list.GroupVersion[:i]
		}
		for _, r := range list.APIResources {
			// The self-subject reviews are granted to EVERY authenticated user
			// by the default system:basic-user ClusterRole — they are how any
			// account asks "can I?" (kubectl auth can-i itself). They are not a
			// business write and not the console's own grant, so the sweep skips
			// them: the claim is about what the console's Role gives it.
			if selfSubjectReview[r.Name] {
				continue
			}
			namespaces := []string{""}
			if r.Namespaced {
				namespaces = []string{Namespace, ConversationsNamespace}
			}
			for _, ns := range namespaces {
				for _, verb := range verbs {
					ok, err := e.K.Can(ctx, sa, verb, group, r.Name, ns)
					if err != nil {
						t.Fatal(err)
					}
					checked++
					if ok {
						t.Errorf("%s must NOT be allowed to %s %s.%s (namespace %q)", sa, verb, r.Name, group, ns)
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no resource was checked")
	}
}

// TestConsoleBackendAccountDeniedEveryWriteVerb is the full matrix
// TestConsoleBackendAccountCannotWriteAndFrontendHoldsNoToken's smoke run
// only samples: every write verb, not only the representative one, across
// every resource the cluster serves (#641).
func TestConsoleBackendAccountDeniedEveryWriteVerb(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	assertNoWriteAnywhere(t, ctx, e, consoleBackendSA, writeVerbs)
}

// assertFrontendHoldsNoToken reads the LIVE pod, which carries what admission
// injected: a token reaches a container only through a volume mounted into it,
// so a pod with no such volume and no such mount has no token file. (Nothing is
// exec'd inside to look for the file itself.)
func assertFrontendHoldsNoToken(t *testing.T, ctx context.Context, e *Env) {
	t.Helper()
	pods, err := e.K.Pods(ctx, "app.kubernetes.io/component=console-frontend")
	if err != nil || len(pods) == 0 {
		t.Fatalf("no frontend pod: %v", err)
	}
	for i := range pods {
		spec := &pods[i].Spec
		if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
			t.Errorf("%s: automountServiceAccountToken must be explicitly false", pods[i].Name)
		}
		for _, v := range spec.Volumes {
			if strings.HasPrefix(v.Name, "kube-api-access") || (v.Projected != nil && projectsToken(v.Projected)) {
				t.Errorf("%s: volume %q carries a ServiceAccount token", pods[i].Name, v.Name)
			}
		}
		for _, c := range spec.Containers {
			for _, m := range c.VolumeMounts {
				if strings.HasPrefix(m.MountPath, "/var/run/secrets/kubernetes.io/serviceaccount") ||
					strings.HasPrefix(m.MountPath, "/run/secrets/kubernetes.io/serviceaccount") {
					t.Errorf("%s: container %s mounts %s", pods[i].Name, c.Name, m.MountPath)
				}
			}
			for _, env := range c.Env {
				if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil {
					t.Errorf("%s: container %s takes %s from a Secret", pods[i].Name, c.Name, env.Name)
				}
			}
			if len(c.EnvFrom) != 0 {
				t.Errorf("%s: container %s takes its environment from %d sources", pods[i].Name, c.Name, len(c.EnvFrom))
			}
		}
	}
}

func projectsToken(p *corev1.ProjectedVolumeSource) bool {
	for _, s := range p.Sources {
		if s.ServiceAccountToken != nil {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- 14.3 ----

// 14.3 The live stream arrives through the frontend as it is written, and a
// message typed in the console comes back to it as an op that CONFIRMS the
// bubble already on screen instead of adding a second one.
func TestConsoleStreamArrivesUnbufferedThroughTheFrontendAndConfirmsATypedMessage(t *testing.T) {
	e := requireEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stamp := fmt.Sprint(time.Now().UnixNano())

	events := openStream(t, ctx, e.Front.URL()+"/api/stream", e.Values.UIToken)

	// The backend writes `resync` the moment the connection opens, and then only
	// a keepalive every 20 seconds. A proxy that buffers would hold it back for
	// longer than that, so a few seconds proves it was flushed as written.
	t.Run("the first event arrives promptly while the backend holds the stream open", func(t *testing.T) {
		ev := awaitEvent(t, events, 5*time.Second, func(ev sseEvent) bool { return ev.name == sseResync })
		if ev.name != sseResync {
			t.Fatalf("expected resync first, got %+v", ev)
		}
	})

	var name string
	t.Run("a live event for a started conversation arrives on the open connection", func(t *testing.T) {
		start := time.Now().Add(-5 * time.Second)
		task := "echo stream " + stamp
		waitFor(t, "the frontend to accept a start", time.Minute, func() (bool, error) {
			code, _ := e.do(t, http.MethodPost, e.Front.URL()+"/api/conversations/start", mustJSON(map[string]string{"task": task}), bearerPrefix+e.Values.UIToken)
			return code/100 == 2, nil
		})
		name = findConsoleConversationSince(t, ctx, e, start)
		ev := awaitEvent(t, events, 30*time.Second, func(ev sseEvent) bool {
			return ev.name == sseConv && strings.Contains(ev.data, name)
		})
		if ev.name != sseConv {
			t.Fatalf("expected a conversation event naming %s, got %+v", name, ev)
		}
	})

	t.Run("a typed message returns as an op and confirms the pending bubble", func(t *testing.T) {
		if name == "" {
			t.Skip("no conversation from the prior subtest")
		}
		e.WaitRun(t, name, 1, 4*time.Minute)
		waitFor(t, "the console thread to carry a real id", 5*time.Minute, func() (bool, error) {
			c, err := e.K.Conversation(ctx, name)
			if err != nil {
				return false, err
			}
			return c.ThreadFor(SourceConsole) != nil, nil
		})
		typed := "echo typed " + stamp
		sent := replyThroughFrontend(t, e, name, typed)
		if !sent.Pending || sent.Kind != msgKindLocal {
			t.Fatalf("a typed message must come back from the reply as a PENDING local bubble: %+v", sent)
		}
		ev := awaitEvent(t, events, time.Minute, func(ev sseEvent) bool {
			if ev.name != sseMessage {
				return false
			}
			var m transcriptMessage
			return json.Unmarshal([]byte(ev.data), &m) == nil && m.ID == sent.ID && !m.Pending
		})
		if ev.name != sseMessage {
			t.Fatalf("no confirming message event for %s", sent.ID)
		}
		// Confirmed, not duplicated: exactly one local bubble carries the text.
		waitFor(t, "the transcript to hold the typed message once, confirmed", time.Minute, func() (bool, error) {
			local := 0
			for _, m := range transcriptThroughFrontend(t, e, name) {
				if m.Kind == msgKindLocal && m.Text == typed {
					if m.Pending {
						return false, nil
					}
					local++
				}
			}
			return local == 1, nil
		})
	})
}

// sseEvent is one server-sent event.
type sseEvent struct{ name, data string }

// transcriptMessage is the subset of a console transcript message these
// assertions read.
type transcriptMessage struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Pending bool   `json:"pending"`
}

// openStream opens the live stream and returns its events as they ARRIVE. The
// reader stops with the context, which closes the connection.
func openStream(t *testing.T, ctx context.Context, url, token string) <-chan sseEvent {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", bearerPrefix+token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := (&http.Client{}).Do(req) //nolint:bodyclose // closed by the reader goroutine below
	if err != nil {
		t.Fatalf("opening the stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("the stream answered %d: %s", resp.StatusCode, b)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		_ = resp.Body.Close()
		t.Fatalf("the stream's content type is %q", ct)
	}
	out := make(chan sseEvent, 256)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		var cur sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.name != "" || cur.data != "" {
					out <- cur
				}
				cur = sseEvent{}
			case strings.HasPrefix(line, "event:"):
				cur.name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				cur.data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}()
	return out
}

// awaitEvent returns the first event the predicate accepts within the bound,
// discarding the ones before it. It fails if the stream closes first.
func awaitEvent(t *testing.T, events <-chan sseEvent, within time.Duration, match func(sseEvent) bool) sseEvent {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("the stream closed before the event arrived")
			}
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatalf("no matching event within %s", within)
		}
	}
}

// findConsoleConversationSince returns the conversation the console's source
// opened after start.
func findConsoleConversationSince(t *testing.T, ctx context.Context, e *Env, start time.Time) string {
	t.Helper()
	var name string
	waitFor(t, "the started conversation", 2*time.Minute, func() (bool, error) {
		items, err := e.K.Conversations(ctx)
		if err != nil {
			return false, err
		}
		for i := range items {
			c := &items[i]
			if c.Spec.Signal != nil && c.Spec.Signal.SourceRef != nil && c.Spec.Signal.SourceRef.Name == SourceConsole &&
				c.CreationTimestamp.Time.After(start) {
				name = c.Name
				return true, nil
			}
		}
		return false, nil
	})
	return name
}

// replyThroughFrontend types a message into a conversation through the
// frontend. A conversation can be answered only once the console holds its
// thread, so the one refusal that says so is waited out, for a bounded time.
func replyThroughFrontend(t *testing.T, e *Env, name, text string) transcriptMessage {
	t.Helper()
	body := mustJSON(map[string]string{"text": text})
	deadline := time.Now().Add(30 * time.Second)
	for {
		code, out := e.do(t, http.MethodPost, e.Front.URL()+"/api/conversations/"+name+"/messages", body, bearerPrefix+e.Values.UIToken)
		if code == http.StatusConflict && strings.Contains(out, "no console thread") && time.Now().Before(deadline) {
			time.Sleep(time.Second)
			continue
		}
		if code/100 != 2 {
			t.Fatalf("reply through the frontend: %d %s", code, out)
		}
		var m transcriptMessage
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("decoding the reply %q: %v", out, err)
		}
		return m
	}
}

// transcriptThroughFrontend reads a conversation's transcript through the
// frontend.
func transcriptThroughFrontend(t *testing.T, e *Env, name string) []transcriptMessage {
	t.Helper()
	code, out := e.do(t, http.MethodGet, e.Front.URL()+"/api/conversations/"+name, nil, bearerPrefix+e.Values.UIToken)
	if code != http.StatusOK {
		t.Fatalf("reading %s through the frontend: %d %s", name, code, out)
	}
	var d struct {
		Transcript []transcriptMessage `json:"transcript"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("decoding the transcript: %v", err)
	}
	return d.Transcript
}
