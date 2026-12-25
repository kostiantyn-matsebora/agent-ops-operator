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

## System pack (`-tags system`, k3d)

- **Status:** PENDING.

## Notes for the comparison

- The action table gained a Module column (task 1.6). Its test now also fails on
  a row with no module. This is an added assertion, not a changed one.
- The layout spike (task 1.7) added and removed temporary tests. The baseline
  counts above are the tree WITHOUT the spike.
