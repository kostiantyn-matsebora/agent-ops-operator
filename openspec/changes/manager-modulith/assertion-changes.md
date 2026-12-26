# Assertion changes — manager-modulith (task 12.8)

Every test whose assertion changed between the baseline (`a9a058ad`) and the
head of section 11, and why. Method: the baseline and head test sources were
diffed with rename detection, then every removed assertion line and every
removed string literal was checked against the new tree.

A rename of a package, a type or a constant is not listed. It changes the
spelling of an assertion and never its meaning.

## Result

- No assertion was weakened, skipped or deleted to go green.
- Top-level tests: 1806 at baseline, 1959 now. 19 top-level test names no longer exist, all accounted for below: 3 deleted in section B (`TestInflightBlocksDispatch`, `TestProcessedInputsSkipped`, `TestResolveActingCoordinatorMatchesChatPackage`) and 16 renamed with their function in section C. Section B also lists subtest cases and whole files, which this count leaves out.

## A. Behaviour changed on purpose

| Test | Was | Now | Reason |
|---|---|---|---|
| `integration/pipeline_test.go` (the busy-ack) | text contains `Noted` | contains `On it` | #537, the legacy read of the inputs list is gone. The queue answers the ack. `channel_test.go` keeps `Noted` for a reply sent to a bound thread, a different message |
| `integration/messagetimeline_test.go`, `exit_test.go`, `memberpool_test.go`, `nestedcoordinator_test.go`, `drain_test.go` | the input is marked in `Status.ProcessedInputIDs` | the input is settled off the `in.conversation` queue (`settleQueuedInputs`, `inputsOf`) | `ProcessedInputIDs` and `Spec.Inputs` are deprecated. Settling the queue is the one record of consumption |
| `integration/replysignal_test.go`, `channel_test.go`, `coordinate_test.go`, `moveperturn_test.go`, `sharedsource_test.go`, `console_test.go` | `len(conv.Spec.Inputs)` and `Spec.Inputs[i]` | `inputsOf(t, conv)` reads the queue | A waiting input lives on the durable queue, never on the record. The expected values are unchanged |
| `conversations/handler/router_test.go` `TestReopenNoticeReachesEveryBoundThread` | the notice fans out, then the phase is persisted | the phase is persisted before the fan-out | A notice must never describe a phase the store does not hold yet |
| `conversations/handler/work_hold_test.go` | one hold case | four cases pin the `holdContinuity` fix | A held report that makes no claim must leave an earlier condition alone. A held report with no reason keeps the default wording |
| `integration/actions_table_test.go` | a route row has 6 cells, a reconciler row has 5 | the table gained a Module column and a row with no module fails | Task 1.6, an added assertion |
| `integration/vocabulary_test.go`, `channelsdomain` constants | `chat.ContractVersion != "4"` | same value, `channelsdomain.ContractVersion` | Renamed only. Listed because the test pins the contract version |

## B. Tests deleted

| Test | Was | Why it goes |
|---|---|---|
| `dispatch` `TestInflightBlocksDispatch` | an inflight input blocks dispatch | Strict seriality is the bus's convoy queue now, never a check in `dispatchNext`. Pinned by the bus conformance suite (`lib/cqrs-command`) |
| `dispatch` `TestProcessedInputsSkipped` | a processed input is skipped | There is no processed list. A settled input leaves the queue |
| `chat/coordinator_owner_reach_test.go`, `controller` `TestResolveActingCoordinatorMatchesChatPackage` | two copies of the acting-coordinator resolution agree | One copy exists now. `coordination/domain` and `runtimepod/actingcoordinator_test.go` pin it |
| `state/stores_test.go` case `signals have no Append`, `a conversation index does not list signals`, `a signal index does not list conversations` | the shared `Stores` inventory refuses a cross-kind call | Signals left the shared inventory. The signals module owns its store, pinned by `signals/store/indexes_test.go` (`TestSignalDeclarationsDeclareTheirIndexesAndTheExpiry`) |
| `state/static_test.go` | `Conversation state is reachable only through state.Store (internal/state/kube ...)` | The paths moved to `foundation/state`. The rule is the same and the test now names the new paths |

## C. Tests renamed with the function they pinned

Each moved to the new owner with its assertion unchanged. The function was folded into another or renamed.

| Old test | Now |
|---|---|
| `TestRuntimeStartBackoff` | `runtimes/domain` `TestStartBackoff` |
| `TestWorkspaceRepoCredSecretKeyUnknownTypeIsBlank` | `runtimes/domain/rules_test.go` (`RepoCredSecretKey`) |
| `TestAllCoordinatorRequests*` (3) | `foundation/reconcilers/requeue_test.go` |
| `TestIconSyncReconcilerClearsAStaleCondition...` | `foundation/iconsync/reconciler_test.go` |
| `TestCallerChannel*`, `TestCallerConversation*` (6), `TestStatusFor*` (2), `TestProjectConversationNamesThePipeline...` | the checks moved into `coordination/domain` and `coordination/handler/verbs_test.go`. `cmd/manager/httpapi/coordinate_test.go` keeps the HTTP edge, wrong token and the 409 |
| `TestChatChannelNilWhenUnnamedOrUnknown` | `cmd/manager/httpapi/signal_edge_test.go`, unknown channel |

## D. Follow-ups, not assertion changes

These are findings of the section 12 run, routed rather than fixed here.

| Finding | Owner |
|---|---|
| `.github/scripts/review-rules.py` still routes `platform/manager/internal/ingest/**` to `signal-rules`. The rule's frontmatter now names `platform/manager/internal/signals/**`, so `review-rules.test.sh` fails `every path a scoped rule's own frontmatter names routes to that rule` | deployment-engineer |
| `.github/tests/testing-station.test.py` named `internal/state/conformance/suite.go`. Updated to `internal/foundation/state/conformance/suite.go`, the path `.github/review-triage.json` already holds. A path update only | testing, done in this run |
| `go test -race` reports a data race inside `nats.go` v1.39.1 `jetstream.(*kvs).WatchFiltered` (close of the channel against a send), in `foundation/state/nats` and `cmd/manager`. The identical race reproduces on the baseline tree, so it is pre-existing | backend-developer, upstream dependency |
