## 1. Measure and spike before any code

- [ ] 1.1 Measure the share of runs carrying more than one input, from `runs[].inputs` in the run history of the live install, and record the verdict in `design.md` D7. Verify: the number is written and D7 is either confirmed or reopened with the user. — **BLOCKED on this machine**: a remote implementing session has no live install to read. D7 records this and proceeds on Option A unmeasured. A person with install access still owes this measurement.
- [ ] 1.2 Spike on a real NATS server: can the input family keep records with no age limit, and can a claim attach only one key's convoy queue. Also check whether a chat signal's stored `Signal` outlives its `in.signal` message. Verify: a throwaway test passes, and the answers are written in `design.md` D1 and D3. — **Two of three answered**: `ClaimKey` attaching only one key's convoy queue is proven against a real NATS server by `conformance/keyscoped.go`'s `testKeyClaimIgnoresOtherKeys`/`testKeyClaimOneInFlightPerKey` (`go test ./internal/commandbus/nats/... -race` passes). The `Signal` question is resolved by reading code, in `design.md`'s Open Questions. **Still open**: whether the family's records bucket itself can hold no age limit — that is task 2.2's own build and verification, not yet done.
- [x] 1.3 Spike a runtime pod consuming its own queue. Verify: the evidence for refusing it is written in `design.md` D8. — **Answered by architecture, not an empirical spike**: `invariants.md`'s adapter-RBAC row and the bus spec's "nothing except the manager talks to the bus server" already forbid it. Evidence written in D8.
- [x] 1.4 Check that `Peek` can read a convoy queue's waiting messages. Verify: a test proves it, or `design.md` lists the console read as its own task. — **Proven**: `Peek`'s hand-over-only gate is removed (`records.go`'s `eligible` never had one), and `conformance/handover.go`'s `testPeekWorksOnAnyQueue` passes against both backends, real NATS included.

## 2. The input family in the bus

- [x] 2.1 Declare `in.conversation` in the inventory with no time to live, an unbounded retry that never drops, and an ack wait longer than the runtime's run limit. The convoy queue behaviour itself is #532's. Verify: an inventory test asserts each of the three, and a test fails an input past the other queues' attempt limit and finds it still waiting. — **Done**. `Policy.Attempts` and `Policy.AckWait` both gained a zero-means-unbounded/bus-default convention. Both backends' claim, key-claim and renewal paths thread it through (`entrylog`'s shared fold, `nats`'s own `viewOf`, `nats`'s JetStream `MaxDeliver: -1`). `conformance.testUnboundedAttemptsNeverGoesDead` fails a declaration past every bounded queue's attempt limit and finds it still `Retrying`, never `Dead`. `TestAckWaitOverridesTheBusLease` (one per backend) proves the ack-wait override itself.
- [ ] 2.2 Keep the family's records in a bucket with no age limit. Verify: a test leaves an input past every other queue's retention and finds it waiting. — **Confirmed necessary, not yet built**: the shared `cbtasks` bucket carries a bucket-wide `TTL` (`nats/bus.go`'s `Open`), so the family needs its own bucket. Doing it needs a second `jetstream.KeyValue`, `taskMirror` watching both streams and merged listing, and `getDoc`/`putDoc`/`sweep.go`'s `drop` routed by queue family — real NATS watch/mirror surface this repo's own `gotchas.md` already flags as easy to get subtly wrong, so left for a dedicated pass with its own empirical verification rather than rushed here.
- [x] 2.3 Add `ClaimKey` as an optional interface and `Purge(queue, key)` to the `Bus` interface, in both backends. Verify: the conformance scenarios pass on `memory` and `nats`, a key-scoped claim never returns another key's message, and a purge records no success. — **Done**: `commandbus.go`'s `KeyClaimer` and `Bus.Purge`, implemented in `memory` and `nats` on the shared `entrylog` plans (`PlanClaimKey`, `PlanPurgeKey`, `TypePurged`). `go test ./internal/commandbus/... -race -count=1` passes (includes the real-NATS suite), and `golangci-lint` reports 0 new issues.
- [x] 2.4 Declare in the `memory` backend that inputs do not survive a restart, and refuse it above one replica as today. Verify: a test asserts the refusal and the docs line. — **Already true, pre-dating this change**: `cmd/manager/commandbus.go`'s `commandBusBackendFromEnv` refuses `memory` above one replica regardless of queue, design D-13/task 4.4 of `async-command-bus`, asserted by `TestCommandBusBackendFromEnvRefusesMemoryAboveOneReplica` and `TestMainExitsWhenMemoryIsSelectedAboveOneReplica`. `design.md`'s D1 bullet 4 is the docs line, written for this family specifically.

## 3. The manager on the queue

- [ ] 3.1 Submit every input through the queue in `signalroute/conversation.go` (the chat signal path), `chat/router.go` and `chat/coordinate.go`. The command id is the submit's idempotency key, per design D9. The signal path uses the payload blob key, since its input id is random. The other two use the input id. Keep the budget reset beside the submit. Verify: a unit test per caller finds one waiting input and no entry on the record, and the same signal delivered twice leaves one input.
- [ ] 3.2 Make `GET /work` claim the conversation's own key and drop the 2 second record poll. Verify: an envtest shows an idle pod receives a new input within one poll, and a second claim returns nothing while one is inflight.
- [ ] 3.3 Keep `Inflight` as the current run with the task uid and the claim's token, and settle in `POST /work/done`. Verify: a retried report settles once and records one run.
- [ ] 3.4 Fail with a delay on an unavailable context and when the pod is gone. Verify: an envtest holds an input through a context outage and runs it after.
- [ ] 3.5 Derive the phase and the capacity check from the queue's statistics and the current run. Verify: the existing capacity and phase tests pass unchanged.
- [ ] 3.6 Purge the queue on delete and release the payload blobs from the waiting inputs. Verify: an envtest deletes a conversation with two waiting inputs and finds neither the queue nor the blobs.
- [ ] 3.7 Serve queued inputs through `/state/conversations` from the queue. Verify: the state read test lists the waiting inputs.

## 4. The record and the migration

- [ ] 4.1 Read a legacy input from a record and move it to the queue by a leader sweep on a timer, idempotent by input id, then clear it. Verify: a test moves two legacy inputs once each, and an input appended after the first sweep is moved by the next.
- [ ] 4.2 Mark `Inputs` and `ProcessedInputIDs` deprecated in the Go record, the CRD and the `kube` mapping. Verify: CRD regeneration is clean and the `kube` mapping tests pass.
- [ ] 4.3 Remove the input-list reads from the 13 files that had them, including the busy-ack in `chat/router.go`, `chat/fanout.go` and `httpapi/server.go`. Verify: a grep for the fields finds only the migration code and the deprecated field.

## 5. Unit tests

- [ ] 5.1 Run `go build ./... && go vet ./... && go test ./...` in `platform/manager` and fix every failure the change caused. Verify: exit 0 on the whole module.
- [ ] 5.2 Run the full envtest suite with `KUBEBUILDER_ASSETS`. Verify: exit 0.
- [ ] 5.3 Run `go test -race` over `internal/commandbus/...`, `internal/httpapi/...` and `internal/controller/...`. Verify: no data race reported by this change.
- [ ] 5.4 Run the console's `vitest` and `npm run test:e2e` if the work queue view changed. Verify: both pass, or a line says the view did not change.

## 6. System tests

- [ ] 6.1 Add a system lane that restarts the bus and the manager with inputs waiting and finds every input delivered once. Verify: the lane passes in `platform/manager/test/system/`.
- [ ] 6.2 Add a system lane that rolls the manager while a replica of the earlier release still appends to the record, and finds every input run once. Verify: the lane passes.
- [ ] 6.3 Add a system lane with a run longer than the ack wait of the other queues. Verify: the input is not delivered a second time.
- [ ] 6.4 Run the pack on a cluster and the dispatched `system-smoke.yml`. Verify: both green, and the result is recorded.

## 7. Documentation

- [ ] 7.1 Update the reference docs named in the proposal's Impact: `concepts.md`, `contracts.md`, `contracts/runtime.md`, `configuration.md`, `console.md`, `testing.md`, and regenerate `crds/conversation.md` and `crds/conversation-input.md` with `docs-generate.py`. Verify: `docs-generate.py --check` passes and a grep of those pages finds no claim that inputs live on the record.
- [ ] 7.2 Update `.claude/rules/invariants.md`, `terminology.md` and `wiring.md` where they describe the input queue. Verify: a grep finds no stale claim.
- [ ] 7.3 Add the `docs/CHANGELOG.md` entry under `[Unreleased]` with the migration and the "N-1 is not a rollback target after the first sweep" warning. Verify: the entry names both releases.
- [ ] 7.4 Adopter site: check `introduction.md`, `getting-started.md`, `installation.md` and `docs/guides/*`, add the upgrade note to `installation.md`, and record the pages that needed no change. Verify: the note exists and the others are listed.
- [ ] 7.5 Run `publication-guard.py --counts` and `retired-vocabulary-guard.py --counts`. Verify: both 0.
