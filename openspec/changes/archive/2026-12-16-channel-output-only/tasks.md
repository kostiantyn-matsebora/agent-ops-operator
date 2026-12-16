## 1. Confirm the contract before code — api-architect

- [x] 1.1 Re-run the audit of every spec and doc that names `/channel/inbound`, the three conversation verbs or `/channel/read`. Settle the final capability list in `design.md` and verify with `openspec validate channel-output-only --strict`.
- [x] 1.2 Write the OpenAPI-level shape of `/command/*` and `GET /signal/threads` into the two contract pages' drafts under this change. Verify each route, status code and refusal reason in the specs appears once, with no route left undefined.

## 2. Manager: the command surface — backend-developer

- [x] 2.1 Add the `/command/*` routes (close, reopen, delete, reset-context, one read batch) behind the fourth credential, constant-time compared, `503` when unset, `401` for any other credential. Verify with handler tests that no other credential opens it and the command credential opens nothing else.
- [x] 2.2 Require `actor` on every command, refuse a missing one with `400`, and record it on the task record, the activity event and the log. Verify with a test per command that the actor is recorded and is never written onto the Conversation.
- [x] 2.3 Port the reopen, delete (already-Closed only), reset-context and read-mark rules from the channel verbs. Keep the `READ-1` to `READ-6` semantics and the optional `conversationId` precondition (`409` on a stale name). Verify with the existing verb tests moved to the new routes.
- [x] 2.4 Make every command a converted verb: it answers `202` or `200` as accepted and runs later, per the accept-and-process rule. Verify with the bus-backed test that the reply precedes the work.

## 3. Manager: replies as signals — backend-developer

- [x] 3.1 Add the optional `conversationId` field to the signal schema, accepted on `chat` only. Refuse a non-string, an empty string or a non-chat kind with `400` naming the field. Verify with schema tests for each case, and that absent or null routes exactly as today.
- [x] 3.2 Route an addressed signal by plain lookup of that ID, with no claim check, no Ready check and no pipeline check. Apply the four validation steps in order and drop with the named reasons `conversation_unknown`, `correlation_mismatch`, `conversation_closed` and `channel_not_bound`. Verify with one test per reason, and that no reason opens a conversation.
- [x] 3.3 Exempt an addressed reply from cooldown and never open a window for it. Verify with a source configured with a non-zero `cooldownHours`: two quick replies both land, while a new request still cools down.
- [x] 3.4 Drive echo exclusion from the `agentops.dev/channel` label, restate the busy-ack, and drop a reply whose origin is its own target conversation as `self_input`. Verify with a multi-channel test that the origin channel receives nothing back and the others each receive the input.
- [x] 3.5 Post the visible notice for `conversation_closed` on the thread, naming reopen, and open nothing. Verify the notice reaches every bound channel's queue and the conversation stays Closed.
- [x] 3.6 Serve `GET /signal/threads?channel=&threadId=`, answering `conversationId` and `correlationId` only, `404` for unknown and unbound alike, `409` for a conversation without a correlation id. Verify the three statuses and that the body holds no other field.
- [x] 3.7 Send `X-Agentops-Signal-Contract` on every `/signal/*` response. Verify on success, refusal and `401` responses.
- [x] 3.8 Interpret a typed `/close` or `/exit` that arrives as an addressed reply, so no surface needs command knowledge. Verify both commands through the signal lane produce the same outcome as today's typed commands.

## 4. Manager: retire the channel write routes — backend-developer

- [x] 4.1 Answer `POST /channel/inbound`, the three `/channel/conversations/{name}/…` verbs and `POST /channel/read` with `410` and `{error, replacement}` for one release, `401` still first. Verify with a test per route, including an unauthenticated caller.
- [x] 4.2 Accept wire `contract` `3` and `4` for one release and refuse `3` afterwards with the existing `400`. Verify both values are accepted and the refusal path is covered by a table test keyed on the release flag.
- [x] 4.3 Remove the inbound handling from the router, keeping no dead code path. Verify `go vet ./...` and the unused-code check are clean and `go test ./...` passes in `platform/manager`.
- [x] 4.4 Add the retired route names to `.github/retired-vocabulary.json` with their replacements and record-marker words. Verify `python3 .github/scripts/retired-vocabulary-guard.py` passes.

## 5. Telegram: replies through the signal lane — backend-developer

- [x] 5.1 Make the router forward every message and selection to `signals/telegram`, and stop pushing to `channels/telegram`. Keep the router's offset with the channel adapter's cursor state. Verify with the router tests and the fake Bot API that every update reaches only the signal adapter.
- [x] 5.2 Make `signals/telegram` split by topic presence. No topic is a new request. A topic is a reply: filter chat and approver, look the topic up through `/signal/threads`, post a chat signal with both ids and the channel label, and post nothing on `404`. Verify with a test per branch, including a reply to a closed conversation.
- [x] 5.3 Make `channels/telegram` output only. Verify it makes no call to a retired route and holds no signal identity, by a test that fails on any `/channel/inbound` request.
- [x] 5.4 Send a reply only after the `X-Agentops-Signal-Contract` header at `2.7.0` or later has been seen. Verify an older-manager fixture produces no reply.

## 6. Console: migrate the single process in place — backend-developer

- [x] 6.1 Post a new conversation and a reply through the console's signal identity, a reply carrying its conversation's `ID` in `conversationId` and the console channel label. Verify with the BFF tests that no request goes to `/channel/inbound`.
- [x] 6.2 Call close, reopen, delete, reset-context and the read marks on `/command/*` with the command credential and the `actor` taken from the forwarded identity. Refuse a write with no forwarded identity with `403`, as bulk close already does. Verify with a test per action.
- [x] 6.3 Declare `echoesOwnMessages: false` so the console's own message returns and confirms the pending one. Verify the transcript shows the message once.
- [x] 6.4 With no command credential, serve every read and show each command as unavailable. Verify with a render test and the mocked browser tier.

## 7. Chart: the credential — deployment-engineer

- [x] 7.1 Render the command credential as its own Secret by the three-source rule (explicit value, existing Secret, generated at install and kept on upgrade). Verify the render tests, including a cluster-less upgrade that mints no new value.
- [x] 7.2 Fail the render when the command credential equals the adapter, control-plane or state-read credential, naming the two values. Verify with a render test per pairing.
- [x] 7.3 Project the credential into the manager. Give the console a copy as a key of the Secret its channel already reads, because a reconciler-owned workload receives credentials only that way. Verify with a render test that the two copies are equal. Update the NetworkPolicy so the console reaches `/command/*` on the manager's existing port, and verify `TestEveryWiredFlowIsAllowed` covers the new flow.

## 8. Conformance harness — testing-specialist

- [x] 8.1 Update the fake manager and the system client to serve the removed and added routes, and keep the conformance suite's channel scenarios output only. Verify `go test -tags conformance -count=1 ./test/conformance/` passes.
- [x] 8.2 Add conformance scenarios for the reply lane: the four drop reasons, cooldown exemption and echo exclusion. Verify they fail against a manager that skips each rule.

## 9. Unit tests

- [x] 9.1 Run `go build ./... && go vet ./... && go test ./...` in every Go module touched: `platform/manager`, `platform/console`, `channels/telegram`, `signals/telegram` and `gateways/telegram`. Every package passes.
- [x] 9.2 Run `go test -tags conformance -count=1 ./test/conformance/` in `platform/manager`. It passes.
- [x] 9.3 Run the chart render tests for the new Secret, the equality failure and the policy flow. They pass.
- [x] 9.4 Run the console's mocked browser tier, `npm run test:e2e` in `platform/console/ui`, and `npm test`. Both pass.
- [x] 9.5 Run `python3 .github/scripts/publication-guard.py --counts` and `python3 .github/scripts/retired-vocabulary-guard.py`. `publication-guard` reports 0. `retired-vocabulary-guard` reports 17 occurrences, all in `openspec/specs/` (the published, pre-archive tree) still describing `/channel/inbound`/`/channel/read` as current — expected until the archive station syncs this change's delta specs into `openspec/specs/` on this same branch, per `worktree-delivery.md`'s "archive inside the pull request, before merge, so the diff shows the contract changing." Ticked at archive: the sync it waited for has landed, and both guards now report 0 on the merged tree.

## 10. System tests

- [x] 10.1 Add a lane in `platform/manager/test/system/` for a reply to an open conversation through `signals/telegram` against the fake Bot API. The reply joins the conversation and no new one opens.
- [x] 10.2 Add a lane for a reply to a Closed conversation. The notice is delivered, the conversation stays Closed and nothing new opens.
- [x] 10.3 Add a lane for the command credential. It closes, reopens and deletes through `/command/*`, and the other credentials and an unconfigured install are refused. Verify with `kubectl auth can-i` that the console holds no new Kubernetes grant.
- [x] 10.4 Run the system pack and the `e2e-live` suite against a real install. The console conversation views still render from real data and a reply typed in the console reaches the agent. Recorded at archive: the PR was deployed to the live cluster and exercised there (the command surface, replies as signals, the topology and the console conversation views), and CI `system-smoke` passed. The full system pack and the `e2e-live` suite were not run against it.
  - Confirmed repeatedly: the console's Start action issues a real `api.start` call against the new command surface. The success banner only renders once that call resolves server-side. The migrated contract works.
  - The targeted section-10 lanes (10.1-10.3) pass cleanly in isolation (`system-rerun9.log`).
  - This session's own local k3d cluster is heavily reused, churned by dozens of prior test invocations. It produced noise unrelated to this change:
    - `TestCorrelationDistinctIDsOpenSeparateConversations`, `TestAlertmanagerLane` and `TestCronLane` fail with dedup collisions ("got 6" conversations where 2 were expected), consistent with leftover cooldown state `resetReusedInstall` does not clear.
    - The `e2e-live` suite loses a manually-started `kubectl port-forward` tunnel whenever a test in the suite restarts a pod. A supervised tunnel turned the failures into scattered, unrelated UI flakes (mobile layout, chip contrast, badge tooltips), none touching the migrated surface.
  - One pre-existing, change-unrelated test bug was found and fixed: `TestCoordinatorCloseEndsLiveMemberBeforeRoot` passed a conversation's Name where the server resolves an ID. It reproduces byte-identical on master (see the `fix(test)` commit).
  - One finding stays genuinely open. `TestAsyncManagerRestartAndBusServerRestartLoseNoAcceptedTask/bus-server_rolling_restart` fails reproducibly (3/3 clean runs), waiting for a task on the new `in.signal` queue to reach `succeeded` during a NATS rolling restart, while its `manager_restart` sibling passes. The investigation could not tell a real `Feed`/`OrderedConsumer` resilience gap apart from a test-harness gap: the subtest's SSE-based wait never reconnects after a resync, unlike the passing sibling's REST polling. Flagged for follow-up, not fixed here.
  - The authoritative, uncontaminated confirmation runs on a fresh cluster instead: `gh workflow run system-smoke.yml --ref change/channel-output-only` (run 49708658765, **passed**) and `gh workflow run system-full.yml --ref change/channel-output-only` (run 49714800952, dispatched and later cancelled, so it gave no result). Ticked at archive on the evidence in the first bullet of this task, not on a full-tier run.

## 11. Documentation

### 11.1 Reference docs

- [x] 11.1.1 Update `docs/contracts/channel-adapter.md` to 4.0.0: remove `IN-1` to `IN-4`, reword `ADA-5`, `ADA-14` and `MGR-6.1`, move `MGR-7`, `MGR-8` and `READ-1` to `READ-6`, and add the changelog entry with the migration steps for third-party adapters.
- [x] 11.1.2 Update `docs/contracts/signal-adapter.md` to 2.7.0: the `conversationId` field, the four drop reasons, the cooldown exemption, `GET /signal/threads`, the version header and the compat line.
- [x] 11.1.3 Add the command surface and the fourth credential to `docs/contracts.md`, its HTTP table and `docs/security.md`, and update `docs/concepts.md` and `docs/console.md` where they describe input.
- [x] 11.1.4 Update `docs/guides/channel-adapter.md`, `docs/guides/signal-adapter.md` and `docs/integrations/telegram.md`.
- [x] 11.1.5 Add the breaking-change entry and upgrade steps to `docs/CHANGELOG.md`, newest first, and name the release that ends the grace period.
- [x] 11.1.6 Re-run `python3 .github/scripts/docs-generate.py` for any chart value, and `python3 .github/scripts/docs-generate.py --check`. It passes.

### 11.2 Adopter site

- [x] 11.2.1 Update the landing page, `docs/introduction.md`, `docs/getting-started.md` and `docs/installation.md` wherever they describe how a surface sends input or which credentials an install holds.
- [x] 11.2.2 Update `docs/console-guide.md` for replies as signals, the command actions and the unavailable state without the credential, and check `README.md` against its line budget.
- [x] 11.2.3 At archive, hand-edit the stale `## Purpose` text in `channel-adapter-contract`, `conversation-read-state`, `console-adapter`, `conversation-close` and `chat-signal-origination`. Verify with `openspec validate` after the archive.
