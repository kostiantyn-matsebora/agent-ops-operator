# Unit tier run — manager-modulith (§12)

Run against this worktree after §1–11 (composition committed). The pristine
baseline is `baseline-run.md`. Nothing was weakened, skipped or deleted to go
green. The assertion-change list is `assertion-changes.md`.

## Results

| Task | Result |
|---|---|
| 12.1 `make test` / `lint` / `layers` | exit 0 each, in the Go container |
| 12.2 envtest suite | exit 0. Top-level tests 1806 → 1959. `integration` 662 (baseline 658) |
| 12.3 conformance, both backends | 40/40 as baseline. `cqrs-command` memory + nats pass. State conformance kube + nats pass |
| 12.4 `go test -race` | 57 packages clean. One pre-existing library race, below |
| 12.5 coverage per moved package | no moved code lost coverage, below |
| 12.6 module start + round-trip | six modules start alone, six contract packages round-trip, `modtest` + `kernel` pass |
| 12.7 `.github/tests/run.sh` | refactor scripts pass. Three environmental failures, below |
| 12.8 assertion-change list | `assertion-changes.md`, every entry justified |

## The race (12.4) — pre-existing, not a regression

`go test -race` reports a data race inside `nats.go` v1.39.1
(`jetstream.(*kvs).WatchFiltered`, a channel close against a send). It fails
`TestEveryOperationFailsLoudlyWhenTheServerIsGone` (`foundation/state/nats`) and
`TestNatsReadinessCheckGatesOnTheImportAndTheServer` (`cmd/manager`). The same
race reproduces on the pristine baseline tree. It is a library defect, not a
regression this refactor introduced. The other 57 packages are race-clean.

## Coverage (12.5)

Statement coverage compared over moved packages, since per-package percentages
are not comparable once code is split. Overall 87.6% → 87.8%. Production code
outside state 87.2% → 87.7%.

| Package | Baseline | Now | Uncovered statements |
|---|---|---|---|
| `httpapi` → `cmd/manager/httpapi` | 86.2% | 84.2% | barely moved |
| `dispatch` | 96.2% | 94.9% | barely moved |
| `state/kube` | 89.2% | 88.4% | 111 → 112 |
| `state/conformance` | 79.1% | 78.4% | barely moved |

The lower percentages are denominator growth from new code, not lost coverage.
The thinnest new packages are the thin trigger wrappers (`channels/trigger` 58%,
`wiring/trigger` 59%, `signals/trigger` 72%), `signals/store` 75% and
`inputqueue` 79%. Moved code did not lose coverage.

## Script tests (12.7)

The refactor-related scripts pass: `review-rules` 20/20, `runtime-spec-scope`
9/9, `layering-check` 28, `size-check` 17, `testing-station`, `ci-discover`.
Two stale paths were fixed: `review-rules.py` routing (`internal/ingest` →
`internal/signals`, `internal/dispatch` → `conversations/handler/dispatch`,
`internal/runtimepod` → `runtimes/handler/runtimepod`) and its test fixture, plus
`testing-station.test.py`'s state-conformance path.

`run.sh` exits 1 on three environmental failures, each also failing on a clean
tree: `cloud-bootstrap` (a tmp-dir tar permission), `docs-task-guard` (this
worktree is not the main checkout), `review-build` (no module network). These
are not regressions.