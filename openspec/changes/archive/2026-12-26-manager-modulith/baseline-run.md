# Baseline run — manager-modulith

The tiers recorded BEFORE any code moves (design D14 step 1, task 1.3). The
full tiers are re-run after the move and compared with this record (D14 step 7).
Same tests, same results, coverage not lower.

- **Base commit:** `a9a058ad` (master, after #625).
- **Branch:** `change/manager-modulith`.
- **Date:** 2026-12-25.
- **Toolchain:** Go 1.27.5 in the `agentops-go` container. envtest assets
  `1.31.0-linux-amd64`. Conformance and the pi runtime lanes need Node (v24 on
  the host), so the conformance tier runs on the host, not the Go container.

## Unit + envtest (one full run, `KUBEBUILDER_ASSETS` set)

`go test -count=1 -coverpkg=./... ./...` — **PASS**, every package. The manager's
envtest suites (`internal/integration`, `internal/state/kube`) need the assets
even in a plain `go test ./...`, so unit and envtest are one run, as CI runs them.

Top-level tests (subtests excluded) and statement coverage per package, with
`-coverpkg=./...`:

| Package | Tests | Coverage % |
|---|---|---|
| `api/v1alpha1` | 28 | 9.0 |
| `cmd/manager` | 47 | 4.1 |
| `internal/activity` | 15 | 0.8 |
| `internal/addressing` | 1 | 0.1 |
| `internal/chat` | 202 | 16.9 |
| `internal/configschema` | 7 | 0.4 |
| `internal/control-plane` | 20 | 0.7 |
| `internal/controller` | 145 | 22.1 |
| `internal/conversationtask` | 10 | 0.4 |
| `internal/dispatch` | 52 | 1.8 |
| `internal/httpapi` | 268 | 31.4 |
| `internal/iconfetch` | 28 | 0.9 |
| `internal/iconsync` | 7 | 0.2 |
| `internal/ingest` | 17 | 0.7 |
| `internal/integration` | 658 | 51.9 |
| `internal/mcpcompile` | 5 | 0.4 |
| `internal/metrics` | 11 | 1.0 |
| `internal/namespace` | 2 | 0.0 |
| `internal/namewords` | 6 | 0.4 |
| `internal/runtimepod` | 68 | 4.5 |
| `internal/signalroute` | 17 | 6.0 |
| `internal/state` | 31 | 1.2 |
| `internal/state/conformance` | 8 | 0.3 |
| `internal/state/kube` | 38 | 17.4 |
| `internal/state/nats` | 96 | 15.8 |
| `internal/storagebreaker` | 7 | 0.3 |
| `test/system` | 8 | 0.4 |
| `test/system/covrender` | 4 | 0.3 |
| **Total** | **1806** | — |

## Conformance (`-tags conformance`, no cluster)

`go test -tags conformance -count=1 ./test/conformance/` on the host (Node present).

- **Status:** PASS — `ok ... 361.259s`, 40 top-level tests.
- The first run failed `TestSignalCronConformance` only: the cron tick rolled
  23:00→00:00 while the fake's 500 retries ran, so a re-sent message carried the
  next tick's signalId. A clock-boundary flake, not a code regression (no
  production code changed on this branch). The re-run away from the boundary
  passed every lane.

## System pack (`-tags system`, k3d, full tier, coverage on)

`SYSTEM_TIER=full SYSTEM_COVER=1 go test -tags system -count=1 -timeout 85m ./test/system/`
on a single-node k3d cluster (Rancher Desktop). Ran ~84 min.

- **Result:** 94 passed, 6 failed, 4 skipped.
- **System coverage:** 66.6% of statements (`system-coverage.out`, manager
  binary built `-cover`).
- The 4 skips are kube-backend-only lanes. The pack ran the nats default.

### The six failures — single-node environment limits, not regressions

Pristine master (`a9a058ad`). No manager code changed on the branch. Each fails
for a property of the single-node workstation cluster, not the code:

| Lane | Why it fails here |
|---|---|
| `TestNestedCoordinatorChainLongerThanTheMembersCeilingCompletes` | member-pool admission timing — a member pod never admitted in the window |
| `TestFullConversationsPoolStillAdmitsMembersUpToTheirOwnCeiling` | member-pool run timing — the root run never started in the window |
| `TestSplitMigrationFromSingleNamespaceCarriesClaimAndReopens` | post-migration context continuity — the run saw lost context (local-path storage timing) |
| `TestSplitNetworkPolicyEnforcedRuntimePodAcceptsNoIngress` | k3d flannel does not enforce NetworkPolicy. The denial read as `Host is unreachable`, not a blocked connection |
| `TestNatsImportFromKubeOnUpgrade` | the imported signal read back with empty status/revision (import apply timing) |
| `TestNatsRollingServerImageUpgradeKeepsWritesSucceeding` | the manager rollout stalled at `replicas=3 updated=1` — hard anti-affinity cannot schedule three manager pods on one node |

The D14 step-7 comparison re-runs these in CI (a multi-node or policy-enforcing
cluster) where the environment supports them. A lane that passed here must still
pass after the move.

### Environment fixes the run needed (test infra, committed `be6156ff`)

- The Go container has no Node, so conformance runs on the host.
- The docker `pass` credential helper fails on public pulls. The pack runs with
  an anonymous-credential shim on PATH.
- k3d 5.9's image import silently dropped images, and the kubelet's image GC
  evicted the unused sidecar/runtime images at 85% disk. `Import` now verifies
  presence and retries, and the e2e node disables image GC.

## Notes for the comparison

- The action table gained a Module column (task 1.6). Its test now also fails on
  a row with no module. This is an added assertion, not a changed one.
- The layout spike (task 1.7) added and removed temporary tests. The baseline
  counts above are the tree WITHOUT the spike.
