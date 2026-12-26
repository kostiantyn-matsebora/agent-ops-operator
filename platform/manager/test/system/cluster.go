//go:build system

package system

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	kubeconfigFlag = "--kubeconfig"
	allContainers  = "--all-containers"
	k3sArg         = "--k3s-arg"
)

// Resolved once, and used everywhere the harness shells out to kubectl or
// helm — go:S4036 wants a caller to say explicitly where the binary comes
// from rather than leaving PATH to answer implicitly at each call site. When
// the binary is not on PATH the fallback is the bare name, so the resulting
// exec error is the same "not found" a reader would already expect.
var (
	kubectlBin = lookupBin("kubectl")
	helmBin    = lookupBin("helm")
)

func lookupBin(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return name
}

// Cluster is one k3d cluster and the kubeconfig that reaches it.
type Cluster struct {
	Name       string
	Kubeconfig string
	reused     bool
	// PostRenderer is a Helm post-renderer every install and upgrade passes,
	// set only by the coverage run (cover.go).
	PostRenderer string
}

// EnsureCluster creates the cluster, or adopts a running one when reuse is
// asked for. Traefik and servicelb are disabled: they add startup time and a
// LoadBalancer the chart does not assume, and a Service that behaves
// differently under test than in a typical install is false confidence.
func EnsureCluster(ctx context.Context, name string, reuse bool) (*Cluster, error) {
	c := &Cluster{Name: name}
	exists := exec.Command(lookPath("k3d"), "cluster", "get", name).Run() == nil
	if exists && !reuse {
		if out, err := exec.CommandContext(ctx, lookPath("k3d"), "cluster", "delete", name).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("deleting the stale cluster: %v\n%s", err, out)
		}
		exists = false
	}
	if !exists {
		// The registries file names the pull test's registry as plain HTTP;
		// containerd reads it at start only, so it is given at creation.
		//
		// CreateTemp, never a computed name under os.TempDir(): a predictable
		// path in a world-writable directory is open to a symlink planted
		// there ahead of us, which a fixed name cannot detect or refuse.
		regsFile, err := os.CreateTemp("", "agentops-e2e-"+name+"-registries-*.yaml")
		if err != nil {
			return nil, err
		}
		regs := regsFile.Name()
		// k3d reads it once, at `cluster create` below, and nothing after
		// this function needs it -- unlike the kubeconfig, its lifetime is
		// this function's, not the cluster's.
		defer func() { _ = os.Remove(regs) }()
		_, writeErr := regsFile.Write([]byte(registriesYAML))
		closeErr := regsFile.Close()
		if writeErr != nil {
			return nil, writeErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		args := []string{"cluster", "create", name,
			k3sArg, "--disable=traefik@server:0",
			k3sArg, "--disable=servicelb@server:0",
			// A cgroup v1 host (a Firecracker cloud session is one) makes k3s's kubelet refuse to start
			// by default, and k3d then waits out its whole timeout. Harmless on a v2 host.
			k3sArg, "--kubelet-arg=fail-cgroupv1=false@server:0",
			// The pack imports every image once and the lanes use them minutes
			// later. On a disk-constrained node the kubelet's image GC (default
			// 85% high) evicts the still-unused sidecar/runtime images before a
			// runtime pod needs them, leaving it in ImagePullBackOff. Disable
			// image GC for the e2e node so the imported images persist.
			k3sArg, "--kubelet-arg=image-gc-high-threshold=100@server:0",
			k3sArg, "--kubelet-arg=image-gc-low-threshold=99@server:0",
			"--registry-config", regs,
			"--wait", "--timeout", "180s",
			"--no-lb",
		}
		args = append(args, clusterCAArgs(buildCAPath())...)
		oomArgs, oomCleanup, oomErr := oomFixArgs()
		if oomErr != nil {
			return nil, oomErr
		}
		defer oomCleanup()
		args = append(args, oomArgs...)
		if out, err := exec.CommandContext(ctx, lookPath("k3d"), args...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("k3d cluster create: %v\n%s", err, out)
		}
	} else {
		c.reused = true
	}
	kc, err := exec.CommandContext(ctx, lookPath("k3d"), "kubeconfig", "get", name).Output()
	if err != nil {
		return nil, fmt.Errorf("k3d kubeconfig get: %w", err)
	}
	// CreateTemp, for the same reason as the registries file above: a fixed
	// name under os.TempDir() is predictable, CreateTemp's is not.
	kcFile, err := os.CreateTemp("", "agentops-e2e-"+name+"-*.kubeconfig")
	if err != nil {
		return nil, err
	}
	path := kcFile.Name()
	_, writeErr := kcFile.Write(kc)
	closeErr := kcFile.Close()
	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	c.Kubeconfig = path
	// Wait for the node to be Ready and the local-path provisioner to exist —
	// the context volume is bound by it.
	if out, err := c.Kubectl(ctx, "wait", "--for=condition=Ready", "node", "--all", "--timeout=180s"); err != nil {
		return nil, fmt.Errorf("node readiness: %v\n%s", err, out)
	}
	return c, nil
}

// Delete tears the cluster down and removes the CreateTemp'd kubeconfig
// that reached it -- unlike the registries file, this one lives for the
// cluster's whole lifetime, so it is Delete's to remove rather than
// EnsureCluster's.
func (c *Cluster) Delete() {
	_ = exec.Command(lookPath("k3d"), "cluster", "delete", c.Name).Run()
	if c.Kubeconfig != "" {
		_ = os.Remove(c.Kubeconfig)
	}
}

// Kubectl runs kubectl against the cluster.
func (c *Cluster) Kubectl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, kubectlBin, append([]string{kubeconfigFlag, c.Kubeconfig}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Helm runs helm against the cluster.
func (c *Cluster) Helm(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, helmBin, append([]string{kubeconfigFlag, c.Kubeconfig}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Import loads locally built images into the node so they are never pulled.
//
// ONE IMAGE PER CALL, RETRIED. k3d 5.9 importing a dozen images in one call
// deadlocked inside itself on a hosted runner ("all goroutines are asleep")
// after passing three times with the same list; per-image calls keep a
// single hang from taking the whole run, and a retry rides out the flake.
func (c *Cluster) Import(ctx context.Context, images ...string) error {
	for _, image := range images {
		var last error
		for attempt := 0; attempt < 5; attempt++ {
			cmd := exec.CommandContext(ctx, lookPath("k3d"), "image", "import", "-c", c.Name, "-m", "direct", image)
			out, err := cmd.CombinedOutput()
			if err == nil && c.imagePresent(ctx, image) {
				last = nil
				break
			}
			if err == nil {
				err = fmt.Errorf("import reported success but the image is absent on the node")
			}
			last = fmt.Errorf("k3d image import %s (attempt %d): %v\n%s", image, attempt+1, err, out)
			fmt.Fprintln(os.Stderr, last)
			time.Sleep(10 * time.Second)
		}
		if last != nil {
			return last
		}
	}
	return nil
}

// imagePresent reports whether the node's containerd actually holds image.
// k3d 5.9's import can report success yet drop the image (the flake Import's
// own comment names). Verifying closes the gap between "import returned nil"
// and "the kubelet can use it", so a runtime pod never meets ImagePullBackOff.
func (c *Cluster) imagePresent(ctx context.Context, image string) bool {
	out, err := exec.CommandContext(ctx, lookPath("docker"), "exec", coverNode(c), "crictl", "images", "-o", "json").CombinedOutput()
	if err != nil {
		return false
	}
	var list struct {
		Images []struct {
			RepoTags []string `json:"repoTags"`
		} `json:"images"`
	}
	if json.Unmarshal(out, &list) != nil {
		return false
	}
	for _, img := range list.Images {
		for _, tag := range img.RepoTags {
			if tag == image || strings.HasSuffix(tag, "/"+image) {
				return true
			}
		}
	}
	return false
}

// Forward is a kubectl port-forward to one Service. `kubectl port-forward
// svc/<name>` pins itself to ONE backing pod's IP for its whole life — a
// pod churned out from under it (a replica lane force-deleting the manager's
// pods, as scaleManagerReplicas does) makes the kubectl process exit, and
// every later request through this Forward fails with "connection refused"
// forever, naming a port nothing listens on. Measured live: three unrelated
// tests failed this way after TestReplicasThreeDeliversEveryConsoleThreadInParallel's
// own cleanup restored the replica count, which is exactly the kind of churn
// this forward cannot survive on its own. A supervisor goroutine relaunches
// it on the SAME local port whenever the process exits before Stop is
// called, so a caller's URL() never needs to change.
type Forward struct {
	Port int

	mu      sync.Mutex
	cmd     *exec.Cmd
	exited  chan struct{} // closed once cmd has exited; owned by start, read by supervise
	stopped bool

	namespace  string
	target     string
	remotePort int
	kubeconfig string
}

// URL is the local base URL.
func (f *Forward) URL() string { return fmt.Sprintf("http://127.0.0.1:%d", f.Port) }

// Stop ends the port-forward and its supervisor.
func (f *Forward) Stop() {
	f.mu.Lock()
	f.stopped = true
	cmd := f.cmd
	f.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

var forwardingRE = regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`)

// Forward opens a port-forward on a free local port, waits for it, and
// keeps it alive across a backing pod's death for the rest of this run.
//
// THE FIRST CONNECT TOLERATES A SERVICE MID-ROLLOUT (#568). Under
// SYSTEM_REUSE the harness's per-invocation helm upgrade can leave a
// Deployment (the console's, named in #568) mid multi-step rollout for
// 30-40s after WaitReady already reported it Available — `kubectl
// port-forward` dials whichever pod the Service names AT THAT MOMENT, and a
// pod replaced a step later takes the forward down with it. Retrying
// start() rides that out; failing on the first attempt would not.
func (c *Cluster) Forward(namespace, target string, remotePort int) (*Forward, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	f := &Forward{Port: port, namespace: namespace, target: target, remotePort: remotePort, kubeconfig: c.Kubeconfig}
	deadline := time.Now().Add(90 * time.Second)
	for {
		err = f.start()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(2 * time.Second)
	}
	go f.supervise()
	go watchForward(f.URL()+"/healthz", 3*time.Second, 3*time.Second, f.isStopped, f.kill)
	return f, nil
}

func (f *Forward) isStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

// kill ends the running port-forward process without marking the Forward stopped, so supervise relaunches it.
func (f *Forward) kill() {
	f.mu.Lock()
	cmd := f.cmd
	f.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// start launches kubectl port-forward on f.Port and waits for it to report
// ready, storing the running *exec.Cmd under f.mu. A backing Service with no
// ready endpoint (the pod mid-rollout, #568) makes kubectl print "no
// endpoints available" and exit almost at once — WITHOUT this process-exit
// race, the old code waited out the full 30s timeout on every such attempt,
// so a 30-40s rollout cost one or two wasted attempts instead of the dozen
// 2s-spaced retries this now allows within the same budget.
func (f *Forward) start() error {
	cmd := exec.Command(kubectlBin, kubeconfigFlag, f.kubeconfig, "-n", f.namespace, "port-forward", f.target,
		fmt.Sprintf("%d:%d", f.Port, f.remotePort))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	ready := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if forwardingRE.MatchString(sc.Text()) {
				ready <- true
				return
			}
		}
	}()
	// Exactly one goroutine ever calls cmd.Wait() for this process — a second
	// call is refused by exec.Cmd — so supervise (below) reads this channel
	// rather than waiting on the command itself.
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	select {
	case <-ready:
	case <-exited:
		return fmt.Errorf("port-forward %s exited before becoming ready: %s", f.target, stderr.String())
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-exited
		return fmt.Errorf("port-forward %s never came up: %s", f.target, stderr.String())
	}
	f.mu.Lock()
	f.cmd = cmd
	f.exited = exited
	f.mu.Unlock()
	return nil
}

// supervise relaunches the port-forward whenever its process exits on its
// own, until Stop marks it intentional. A relaunch that fails to come back
// up (the Service genuinely has no endpoint yet) is retried rather than
// given up on — the backing pod it lost is usually mid-replacement.
func (f *Forward) supervise() {
	for {
		f.mu.Lock()
		exited, stopped := f.exited, f.stopped
		f.mu.Unlock()
		if stopped || exited == nil {
			return
		}
		<-exited
		f.mu.Lock()
		stopped = f.stopped
		f.mu.Unlock()
		if stopped {
			return
		}
		for {
			if err := f.start(); err == nil {
				break
			}
			time.Sleep(2 * time.Second)
			f.mu.Lock()
			stopped = f.stopped
			f.mu.Unlock()
			if stopped {
				return
			}
		}
	}
}

// Dump writes the unconditional failure diagnostics: manager and adapter
// logs, the pod list, cluster events and the full YAML of every agentops
// CR. A remote cluster that no longer exists is unreproducible, so a failure
// that did not capture its own context costs a full re-run to learn anything.
func (c *Cluster) Dump(dir string) {
	_ = os.MkdirAll(dir, 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	write := func(name string, args ...string) {
		out, _ := c.Kubectl(ctx, args...)
		_ = os.WriteFile(filepath.Join(dir, name), []byte(out), 0o644)
	}
	write("pods.txt", "-n", Namespace, "get", "pods", "-o", "wide")
	write("pods.yaml", "-n", Namespace, "get", "pods", "-o", "yaml")
	write("events.txt", "get", "events", "-A", "--sort-by=.lastTimestamp")
	write("agentops-crs.yaml", "-n", Namespace, "get",
		"agentprofiles,agentruntimes,channels,channeladapters,conversations,mcpconfigs,mcptoolsets,pipelines,signaladapters,signalsources",
		"-o", "yaml")
	write("helm-values.yaml", "-n", Namespace, "get", "secret", "-l", "owner=helm", "-o", "name")
	// Pod NAMES only: kubectl's combined output can carry a warning line, and
	// an artifact upload refuses a filename with a colon in it.
	out, _ := c.Kubectl(ctx, "-n", Namespace, "get", "pods", "-o", "name")
	for _, line := range strings.Fields(out) {
		pod, ok := strings.CutPrefix(line, "pod/")
		if !ok || strings.ContainsAny(pod, ":/ ") {
			continue
		}
		write("log-"+pod+".txt", "-n", Namespace, "logs", pod, allContainers, "--tail=2000")
		write("log-"+pod+"-previous.txt", "-n", Namespace, "logs", pod, allContainers, "--previous", "--tail=500")
		// A state server's own account of itself: what its meta group looks
		// like and whether it considers the cluster healthy. A bucket refused
		// with "no suitable peers" is invisible in the pod log alone.
		if strings.HasPrefix(pod, "agentops-nats-") {
			for _, ep := range []string{"jsz?meta=1&config=1&streams=1&accounts=1", "routez", "healthz", "varz"} {
				name := strings.NewReplacer("?", "-", "&", "-", "=", "").Replace(ep)
				write("nats-"+pod+"-"+name+".txt", "-n", Namespace, "exec", pod, "--", "wget", "-qO-", "http://localhost:8222/"+ep)
			}
		}
	}
	// The conversations namespace: runtime pods, their MCP ConfigMaps and
	// the housekeeping CronJob's pods, under a "conv-" prefix.
	write("conv-pods.txt", "-n", ConversationsNamespace, "get", "pods", "-o", "wide")
	write("conv-pods.yaml", "-n", ConversationsNamespace, "get", "pods", "-o", "yaml")
	out, _ = c.Kubectl(ctx, "-n", ConversationsNamespace, "get", "pods", "-o", "name")
	for _, line := range strings.Fields(out) {
		pod, ok := strings.CutPrefix(line, "pod/")
		if !ok || strings.ContainsAny(pod, ":/ ") {
			continue
		}
		write("conv-log-"+pod+".txt", "-n", ConversationsNamespace, "logs", pod, allContainers, "--tail=2000")
	}
	fmt.Fprintf(os.Stderr, "diagnostics written to %s\n", dir)
}
