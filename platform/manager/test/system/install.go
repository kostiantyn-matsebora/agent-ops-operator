//go:build system

package system

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// InstallValues is what the pack decides about the install; everything else
// is the chart's default, because a pack that tunes the install tests an
// install nobody runs.
type InstallValues struct {
	Tier              string
	AdapterToken      string
	ControlPlaneToken string
	// CommandToken guards /command/* (channel-output-only, conversation-
	// commands design D-a) — the FOURTH credential, distinct from
	// AdapterToken, ControlPlaneToken and the state-read token: a caller
	// holding any of the other three reaches nothing on /command/*.
	CommandToken string
	// StateReadToken (chart's stateReadAuth.token) opens GET /state/* only —
	// pinned explicitly here (rather than left to the chart's own generated
	// fallback) solely so 10.3's credential matrix has a known value to show
	// commandAuth refuses, beside AdapterToken and ControlPlaneToken.
	StateReadToken string
	UIToken        string
	BotToken       string
	ChatID         string
	// Runtime is the AgentRuntime the stub answers to.
	Runtime string
	// Housekeeping renders the housekeeping CronJob (11.2: off everywhere
	// else, same pattern as claude/k8sMCP below — a nightly-only lane, not
	// the gating tier's).
	Housekeeping bool
	// ExtraSet carries additional `--set` overrides layered on top of
	// valuesYAML, applied in Install (nats-state-store-default's own
	// state_nats_test.go/state_nats_upgrade_test.go lanes use it to pin the
	// install to `kube`, bump the nats image tag, and move back). Never
	// read by valuesYAML itself — helm applies `--set` after `-f`, so these
	// always win.
	ExtraSet []string
}

// DefaultValues is the install the pack runs against. SYSTEM_STATE_BACKEND
// pins the state store backend for CI's kube-fallback smoke run (task 5.7);
// empty leaves the chart's own default (nats) untouched.
func DefaultValues(tier string) *InstallValues {
	v := &InstallValues{
		Tier:              tier,
		AdapterToken:      "e2e-adapter-token-not-a-secret",
		ControlPlaneToken: "e2e-control-plane-token-not-a-secret",
		CommandToken:      "e2e-command-token-not-a-secret",
		StateReadToken:    "e2e-state-read-token-not-a-secret",
		UIToken:           "e2e-ui-token-not-a-secret",
		BotToken:          "1234567890:e2e-fake-bot-token",
		ChatID:            "-1001234567890",
		Runtime:           "stub",
		Housekeeping:      tier == "full",
	}
	if backend := os.Getenv("SYSTEM_STATE_BACKEND"); backend != "" {
		v.ExtraSet = append(v.ExtraSet, "stateStore.backend="+backend)
	}
	return v
}

// valuesYAML renders the values file. Images are the ones the pack built and
// imported, tagged :e2e; the reference runtime bundles are OFF and the stub is
// the release's default runtime, so a route naming nothing runs on it.
func (v *InstallValues) valuesYAML() string {
	claude := "false"
	// The real-runtime lane (TestRealRuntime) is the only consumer of the
	// kubernetes MCP server — it asks the agent to read a live pod name
	// through it. Off elsewhere: it is a real workload pull
	// (containers/kubernetes-mcp-server) that no other lane exercises.
	k8sMCP := "false"
	if v.Tier == "full" {
		claude = "true"
		k8sMCP = "true"
	}
	return v.coreYAML(claude) + v.adaptersYAML(k8sMCP)
}

// coreYAML renders the release-wide part of the values: credentials, runtimes,
// persistence and the console.
func (v *InstallValues) coreYAML(claude string) string {
	return fmt.Sprintf(`# rendered by the system pack
image:
  repository: agentops-manager
  tag: e2e
adapterAuth:
  token: %[1]q
controlPlaneAuth:
  token: %[5]q
commandAuth:
  token: %[6]q
stateReadAuth:
  token: %[7]q
global:
  agentops:
    runtimeDefaults:
      idleTtlMinutes: 1
      contextSync:
        image: agentops-context-sync:e2e
      egressMediation:
        image: agentops-egress-proxy:e2e
      # multi-repo-workspace task 8: the real init container, built from this
      # working tree and imported like every other pack image (images.go) —
      # never the chart's ghcr default, which nothing here builds or imports.
      workspaceSync:
        image: agentops-workspace-sync:e2e
claude:
  enabled: %[2]s
  image: agentops-runtime-claude:e2e
# pi is ON by default and flagged default, which the stub's own "default: true"
# below would collide with, so it is not the default here. It stays ON: the
# manager only gets CONTEXT_SYNC_IMAGE when a chart-declared runtime declares
# contextSync paths, and the pi bundle is the one that does. Without it the pi
# lanes' runtimes get no context-sync sidecar. No pod ever runs this runtime.
pi:
  enabled: true
  default: false
runtimes:
  - name: %[3]s
    default: true
    image: agentops-test-stub-runtime:e2e
    contextStorage: volume
# ONE NODE: k3s's local-path provisioner serves ReadWriteOnce only, and on a
# single node that is exactly what a shared context volume needs. The chart's
# ReadWriteMany default is for a real cluster with a real shared filesystem.
persistence:
  context:
    accessModes: [ReadWriteOnce]
  workspace:
    enabled: true
    accessModes: [ReadWriteOnce]
console:
  enabled: true
  backend:
    image:
      repository: agentops-console-backend
      tag: e2e
  frontend:
    image:
      repository: agentops-console-frontend
      tag: e2e
  auth:
    uiToken: %[4]q
`, v.AdapterToken, claude, v.Runtime, v.UIToken, v.ControlPlaneToken, v.CommandToken, v.StateReadToken)
}

// adaptersYAML renders the integration bundles and housekeeping.
func (v *InstallValues) adaptersYAML(k8sMCP string) string {
	return fmt.Sprintf(`telegram:
  enabled: true
  apiBase: http://agentops-test-fake-bot-api:8081
  channelAdapter:
    image: {repository: agentops-channel-telegram, tag: e2e}
  signalAdapter:
    image: {repository: agentops-signal-telegram, tag: e2e}
  router:
    image: {repository: agentops-gateway-telegram, tag: e2e}
  surface:
    enabled: true
    name: tg-ops
    chatId: %[1]q
    credentials:
      botToken: %[2]q
kubernetes:
  enabled: true
  eventsAdapter:
    enabled: true
    image: {repository: agentops-signal-k8s-events, tag: e2e}
  mcpServers:
    enabled: %[3]s
  mcp:
    enabled: %[3]s
  pipelines:
    enabled: false
prometheus:
  enabled: true
  alertmanager:
    enabled: true
    image: {repository: agentops-signal-alertmanager, tag: e2e}
  pipelines:
    enabled: false
# 11.2: off outside the full tier — the one lane that exercises it
# (TestHousekeepingDryRunRetainsEveryConversation) is itself full-tier-only,
# so the gating smoke tier never builds or installs this image.
housekeeping:
  enabled: %[4]t
  image:
    repository: agentops-housekeeping
    tag: e2e
`, v.ChatID, v.BotToken, k8sMCP, v.Housekeeping)
}

// Install applies the CRDs, deploys the fake Bot API, and installs the chart
// from the working tree.
func Install(ctx context.Context, c *Cluster, v *InstallValues) error {
	root := repoRoot()
	// CRDs FIRST, always: helm installs a CRD only when absent and never
	// upgrades one, and a cluster that carried an older CRD would prune every
	// new field silently.
	if out, err := c.Kubectl(ctx, "apply", "-f", filepath.Join(root, "chart", "crds")); err != nil {
		return fmt.Errorf("applying CRDs: %v\n%s", err, out)
	}
	if out, err := c.Kubectl(ctx, "create", "namespace", Namespace); err != nil && !strings.Contains(out, "AlreadyExists") {
		return fmt.Errorf("namespace: %v\n%s", err, out)
	}
	if out, err := c.Kubectl(ctx, "-n", Namespace, "apply", "-f", filepath.Join(root, "test", "fakebotapi", "deploy", "fake-bot-api.yaml")); err != nil {
		return fmt.Errorf("fake bot api: %v\n%s", err, out)
	}
	// CreateTemp, not a fixed name under os.TempDir(): the old name was the
	// SAME for every cluster, so two e2e runs on one machine would race on it
	// too, not merely predictable to another local user.
	valuesFile, err := os.CreateTemp("", "agentops-e2e-values-*.yaml")
	if err != nil {
		return err
	}
	values := valuesFile.Name()
	// helm reads it once, at the upgrade/install call below, and nothing
	// after this function needs it.
	defer func() { _ = os.Remove(values) }()
	_, writeErr := valuesFile.Write([]byte(v.valuesYAML()))
	closeErr := valuesFile.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if out, err := c.Helm(ctx, "dependency", "build", filepath.Join(root, "chart")); err != nil {
		return fmt.Errorf("helm dependency build: %v\n%s", err, out)
	}
	// No --wait: the context claim binds on FIRST CONSUMER under k3s's
	// local-path class, so it stays Pending until a runtime pod mounts it and
	// helm's waiter would call that a failed install. Readiness is asserted
	// per Deployment instead, by WaitReady.
	args := []string{"upgrade", "--install", Release, filepath.Join(root, "chart"),
		"-n", Namespace, "-f", values, "--timeout", "10m"}
	for _, kv := range v.ExtraSet {
		args = append(args, "--set", kv)
	}
	if c.PostRenderer != "" {
		args = append(args, "--post-renderer", c.PostRenderer)
	}
	out, err := c.Helm(ctx, args...)
	if err != nil {
		return fmt.Errorf("helm install: %v\n%s", err, out)
	}
	return nil
}

// Upgrade re-applies this Env's own install with extraSet layered on top of
// the values it was originally opened with, and waits for every Deployment
// WaitReady already checks (the nats readiness gate, store.go's
// natsReadinessCheck, included — a caller upgrading onto `nats` waits out
// the one-time import here, not in its own poll loop). e.Values itself is
// left exactly as the harness opened it; a caller that needs the override
// again calls this again rather than reading it back off e.Values.
func (e *Env) Upgrade(ctx context.Context, extraSet ...string) error {
	v := *e.Values
	v.ExtraSet = extraSet
	if err := Install(ctx, e.Cluster, &v); err != nil {
		return err
	}
	return WaitReady(ctx, e.K, &v)
}

// UpgradeManager is Upgrade for a change that rolls the manager. Its hard pod
// anti-affinity leaves the new ReplicaSet Pending behind the old pods on this
// pack's one-node cluster, so the rollout is driven through
// restartManagerSchedulable, which clears the affinity and removes what blocks
// the new pods, before readiness is awaited.
func (e *Env) UpgradeManager(ctx context.Context, extraSet ...string) error {
	v := *e.Values
	v.ExtraSet = extraSet
	if err := Install(ctx, e.Cluster, &v); err != nil {
		return err
	}
	if err := restartManagerSchedulable(ctx, e.Cluster); err != nil {
		return err
	}
	return WaitReady(ctx, e.K, &v)
}

// WaitReady waits for the manager and every enabled adapter Deployment.
func WaitReady(ctx context.Context, k *Kube, v *InstallValues) error {
	deployments := []string{
		"agentops-manager", "agentops-adapter-console", "agentops-console-frontend", "agentops-test-fake-bot-api",
		"agentops-adapter-telegram", "agentops-signal-telegram", "agentops-gateway-telegram",
		"agentops-signal-k8s-events", "agentops-signal-alertmanager",
	}
	// The kubernetes MCP server workload renders only under the full tier —
	// see valuesYAML's k8sMCP — so it is the one Deployment this list adds
	// conditionally rather than unconditionally.
	if v.Tier == "full" {
		deployments = append(deployments, "agentops-mcp-k8s")
	}
	for _, d := range deployments {
		if err := k.WaitDeploymentAvailable(ctx, d, 5*time.Minute); err != nil {
			return err
		}
	}
	return nil
}
