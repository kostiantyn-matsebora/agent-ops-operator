## 1. Spikes, before anything is built on them

- [ ] 1.1 From an Actions job, authenticate and run `claude -p "ping" --cloud <session-id> --output-format json` against a throwaway cloud session. Record which credential form works and that the step needs nothing the repository's model steps hold.
- [ ] 1.2 Send a message to a session that has finished and record what the platform answers and whether anything acts on it. Set the binding's age bound from the result.
- [ ] 1.3 Send a second message while the session is mid-turn and record the order the session reads them in.
- [ ] 1.4 Post `@conveyor fix` in a comment on a scratch pull request and record what GitHub does with the mention for the existing `conveyor` organisation. The prefix is `@conveyor` as the spec states, and the result decides only whether the vocabulary file must override it (D-9).
- [ ] 1.5 Decide D-11 with the owner: the session does a delivered `fix` round and pushes, or returns a patch that the model-free job lands. Record the answer in `design.md`.
- [ ] 1.6 If 1.1 shows CI cannot authenticate, stop and re-plan. Sections 3 and 6 shrink to the fallback path.

## 2. The decisions — deployment-engineer

- [ ] 2.1 Add the `command` decision to `.github/scripts/conveyor.py`, extending the one function that already answers `fire` and `gate`, so a label and a comment command share it. Facts: command word, actor permission, loop state, binding, context, form (label or comment). Answers: refuse, ignore, deliver, fall back, nothing.
- [ ] 2.2 Add the testing-loop machine: states `running`, `waiting`, `capped`, `stopped`, `passed`, and the events for the four test commands. Keep the issue's `station:testing` pointer.
- [ ] 2.3 Make keep-going per loop and add the reply naming the new command when the old label hits a capped testing station.
- [ ] 2.4 Add the echo rules of D-7 as facts: sender is the bot, author is the bot, label consumed.
- [ ] 2.5 Add the binding facts: station, id, age, gone. Add the delivery-or-fallback answer.
- [ ] 2.6 Define the named constant `SESSION_AGE_BOUND` in `conveyor.py`, one value per station, with the spec's provisional defaults. Replace them with the result of 1.2.

## 3. The binding and the delivery — deployment-engineer

- [ ] 3.1 Extend the fire record in `remote-implement.py` into the binding marker of D-1, written by the workflow and read only from the bot's comments.
- [ ] 3.2 Add the binding reader and the gone marker.
- [ ] 3.3 Add the delivery program. It builds the D-4 message from a closed command list, caps the context's length, runs `claude -p --cloud` in a step that alone holds the credential, and marks a binding gone on a failed delivery.
- [ ] 3.4 Add the fallback announcement comment.

## 4. Comment commands — deployment-engineer

- [ ] 4.1 Add the comment parser: first line starting with the prefix, command word, context from the rest. The prefix is a value in the vocabulary file.
- [ ] 4.2 Add the `issue_comment` workflow. Ordinary trigger, default branch's copy, never `pull_request_target`, never checks out the head. Authorization reads the collaborators API.
- [ ] 4.3 Perform a comment command's effect in the comment workflow, then place the label and reply, per D-7.
- [ ] 4.4 Make a label placed by a writer post the record comment, and make a label placed by the workflow post nothing.
- [ ] 4.5 Add the CI assertion that pins the trigger set for the new workflow.

## 5. The testing commands — deployment-engineer

- [ ] 5.1 Add `conveyor:test`, `conveyor:test-keep-going`, `conveyor:test-stop` and `conveyor:test-restart` and the `testloop:*` state labels to `.github/conveyor-model/labels.yaml` and `workflows.desired.yaml`.
- [ ] 5.2 Start the testing phase from `conveyor:test` and from a carried standing instruction. Stop it at the end of the round in progress.
- [ ] 5.3 Count the testing rounds against their own budget and extend only with the testing keep-going.
- [ ] 5.4 Put the `testloop:*` label on the pull request and move it with the phase, so it never lags the issue's `station:testing`.
- [ ] 5.5 Post one marked summary comment on the pull request and edit it in place on every stage change. It names the stage, the round, each tier's result and the head judged, and says when the head is stale. Link it from the issue's coverage comment.

## 6. What the sessions do with a message — deployment-engineer

- [ ] 6.1 Add a section to `.github/routines/implement-issue.md` and `test-change.md` saying how to read a `conveyor-command` message, that authorization already happened, and that the context block is a person's request bounded by the command word.
- [ ] 6.2 Make every command re-read state before acting, through `conveyor-state`, and make a repeated command act once.
- [ ] 6.3 Implement the D-11 answer for a delivered `fix`.

## 7. Unit tests

- [ ] 7.1 `python3 .github/tests/conveyor.test.py`: every state against every event of the new testing machine, every combination of facts for `command`, and every row of the echo table.
- [ ] 7.2 `.github/tests/run.sh`: new suites for the parser, the binding reader and writer, the delivery program against a stub `claude`, and the comment workflow's gate.
- [ ] 7.3 A test that every stage of the closed list produces the summary and that five rounds leave one comment.
- [ ] 7.4 A test that a comment from a bot, a stranger and a writer each get the stated answer, and that one command takes effect once through both forms.
- [ ] 7.5 A test that the delivery credential is absent from every other step of its job.
- [ ] 7.6 Update `remote-implement.test.sh` and `conveyor-sweep.test.sh` for the binding and the per-loop keep-going.

## 8. System tests

- [x] 8.1 Not applicable to a cluster. Nothing here is decided by the kubelet, RBAC, an informer or a pod's lifecycle, and no manager or console code changes. The tier that proves it is a dry run on a scratch pull request, recorded on the tracking issue, covering a comment command, a label, a delivery to a live session and a fallback.

## 9. Documentation

### 9.1 Reference docs

- [ ] 9.1.1 `CONTRIBUTING.md`: the command table with both forms, the testing commands, the keep-going split.
- [ ] 9.1.2 `.claude/rules/worktree-delivery.md`, `remote-session.md` and `gotchas.md`: the commands, the session routing, the new failure modes.
- [ ] 9.1.3 `docs/diagrams/conveyor-lifecycle*.mmd`: regenerated.
- [ ] 9.1.4 `docs/security.md`: the `--cloud` delivery credential, that only the delivery step holds it, and the isolation guarantee.
- [ ] 9.1.5 `docs/CHANGELOG.md`: the breaking keep-going change, newest first.

### 9.2 Adopter site

- [ ] 9.2.1 Grep the landing page, `introduction.md`, `getting-started.md` and `installation.md` for the conveyor. Update each that mentions labels or sessions, and state "not applicable" for each that is silent.
