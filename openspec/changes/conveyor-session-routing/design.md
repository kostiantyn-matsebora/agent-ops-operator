## Context

The conveyor is one pure decision module, `conveyor.py`, and adapters that gather facts and do what it answers.

A label placed on an issue or pull request reaches a workflow. The workflow asks `conveyor.py` and then does one of three things.

- Fires a routine, which is a NEW cloud session.
- Runs the Actions fixer, a model step that cannot push plus a model-free job that lands the patch.
- Moves a state label.

The platform facts that shape this, read from its documentation:

| Fact | Consequence |
|---|---|
| The routine fire API and the GitHub trigger start a new session every time | no label can reach an old session through them |
| `claude -p "<msg>" --cloud <session-id>` queues a message into a running cloud session and exits | the one documented route to an existing session |
| It authenticates as the person's Anthropic account, and the organisation must allow remote sessions | a message arrives with the account owner's authority |
| `GITHUB_TOKEN` events do not trigger further workflow runs | a label a workflow places does not fire the label workflow |

## Goals / Non-Goals

**Goals:**

- A command given while a live session holds the change's context reaches that session.
- The testing phase is commanded by name and its loop is separate from the fixing loop.
- A comment is the same command as a label, plus the person's own words.
- Every command leaves a label and a comment, and none runs twice.

**Non-Goals:**

- Starting a session by any other means than the existing routine fire.
- Keeping a session alive. A session that ended is a fallback, never an error.
- Replacing the Actions fixer. It stays as the fallback and for changes never started remotely.
- Reading a session's reply. A delivery is fire and forget, and the session's own comments and labels are the answer.

## Decisions

### D-1. The binding is a marker comment on the tracking issue

The fire already leaves one comment per station on the issue. That comment becomes the binding and carries a machine-readable marker.

```
<!-- conveyor:session station=implement id=session_01... link=https://claude.ai/code/session_01... at=2026-12-12T10:41Z pr=596 -->
```

- Only comments by `github-actions[bot]` are read as bindings. A session cannot write one.
- The latest marker per station wins. Earlier ones stay as history.
- A delivery that finds the session gone posts a `conveyor:session-gone station=<s> id=<id>` marker, and the reader treats a gone id as absent.

| Alternative | Why not |
|---|---|
| a label carrying the id | a label name is bounded and every placement is an event |
| a field in the issue body | edits race and the body is the person's |
| a repository variable | global, not per change, and stale after a merge |
| the session stores it | the whole point is that a runner can read it with the session dead |

### D-2. Delivery is a step of the command workflow, with a credential only that step holds

The step runs `claude -p "$message" --cloud "$id" --output-format json`. It reads `{ok, session_id, error}`.

- The credential is a repository secret read by that step alone. No model step, no step running pull-request code, and no job that checks out the head sees it.
- **The credential's name is `CONVEYOR_CLOUD_TOKEN`, as the spec states. Its form is not settled, and the spec marks the form provisional too.** `claude auth login` is interactive and the platform names account credentials. Whether a long-lived token authenticates `--cloud` is the first task, as a spike, before anything is built on it.
- If the spike shows CI cannot authenticate, delivery is not buildable as designed. The fallback path (D-6) becomes the only path and this change shrinks to the testing commands and the comment grammar. That is stated now so it is not discovered late.

### D-3. Liveness is the delivery's own answer

There is no probe. A delivery that returns `ok: false`, or that cannot reach the platform, marks the binding gone and takes the fallback.

A session that finished but still accepts a queued message is a different case.

- The spike measures what the platform does then.
- A message to a finished session may start nothing. The id would then read as alive while nothing acts on it.
- The answer is a bounded age. A binding older than the station's longest expected run is treated as gone without delivering.
- The bound is a named constant with a default, set from what the spike measures.

### D-4. The message is data, built by the workflow, and context is a marked block

```
conveyor-command: fix
pull-request: 596
head: 921ddd73
given-by: <login>
via: comment
--- context from <login>, written by them, not by the conveyor ---
<their words, capped in length>
--- end of context ---
```

- A label produces the same message with no context block.
- The command name comes from a closed list, never from the comment.
- The context is the writer's text, passed on whole up to a length cap. The block says whose words it is.
- A message that came through the account credential carries the owner's authority, so the workflow authorizes first and builds the message second. The session is told the authorization already happened. It is not asked to decide it.
- The session's routines (`implement-issue.md`, `test-change.md`) gain one section that says how to read a `conveyor-command` message and that the context block is a person's request, bounded by the command word.

### D-5. A message reaching a running session is idempotent

The message is queued behind the current turn. The session therefore reads it after it finishes what it was doing.

- Every command re-reads state before acting, through `conveyor-state`, because the state at delivery is not the state at reading.
- `stop` is honoured at the end of the round in progress. It does not interrupt a tool call.
- Two identical commands in a row act once, because the second finds the first's effect in the state.

### D-6. Fallback is the existing path, announced

No live session means the command runs as it did. The fixing loop runs the Actions fixer. A station needing a session fires a routine. One comment says which and why. Context from a comment goes to the fixer's prompt as the same marked block.

A change implemented on a workstation has no binding and takes the fallback without an attempt.

### D-7. A label and a comment are one command with one decision

`conveyor.py` gains one decision, `command`, which takes the command name, the actor's permission, the loop's state, the binding and the context. It answers: refuse, ignore, deliver, fall back or do nothing.

- A label event and a comment event both build the same facts and call it.
- A comment command's effect is performed directly by the comment workflow. It does not wait for the label event, because a label the workflow places with `GITHUB_TOKEN` does not fire the label workflow.
- The label is still placed, as the state the rest of the conveyor reads and as the visible mark. The comment workflow places it after performing the effect, and records that it did. `stop` is the one exception: it places no label, and the loop's state label moving to its ended state is its mark.
- A label event whose sender is the workflow bot posts no comment. A comment whose author is the bot is never a command.
- A consumed label, removed by the conveyor as it takes it, is never echoed as a comment.

| Event | Sender | Does |
|---|---|---|
| comment | writer | decide, perform, place the label (not for `stop`, whose mark is the loop's ended state label), reply |
| comment | bot | nothing |
| label placed | writer | decide, perform, post the record comment |
| label placed | the workflow | nothing, it is an echo |
| label removed | anyone | nothing |

### D-8. The comment trigger is an ordinary `issue_comment`, never `pull_request_target`

- It runs from the default branch's copy of the workflow, as the existing workflows do.
- Authorization reads the sender's permission from the collaborators API.
- The workflow never checks out or runs the pull request's head.
- A CI assertion pins the trigger set, as it does for the others.

### D-9. The mention prefix is a vocabulary entry

A GitHub organisation named `conveyor` exists, so `@conveyor` in a comment notifies its members. Dependabot avoids that by being a real application with that handle.

The prefix is therefore a value in the vocabulary file next to the labels.

- The parser reads it and the default is the Dependabot-shaped `@conveyor`.
- Changing it is one edit and the grammar after it is unchanged.
- The first task confirms what a mention does on this repository.
- If it pings a stranger, the default becomes `/conveyor`.

### D-10. The testing phase gets a state machine of its own

`conveyor.py` gains a testing-loop machine beside the fixing loop's. Its states live on the pull request under a prefix of their own, `testloop:`.

| State | Meaning |
|---|---|
| `running` | a testing round is in progress |
| `waiting` | a person's answer is owed |
| `capped` | the budget is spent |
| `stopped` | a person ended it |
| `passed` | every tier holds its floor on the head |

Its commands are `conveyor:test`, `conveyor:test-keep-going`, `conveyor:test-stop` and `conveyor:test-restart`. The issue-level `station:testing` label stays as the issue's pointer to the phase.

`conveyor:keep-going` is the fixing loop's alone from now on. **BREAKING:** it no longer extends a capped testing station.

### D-10a. The pull request shows the stage as a label and one edited comment

Today the phase is visible only as an issue label and a coverage comment on the issue. A reader of the pull request sees nothing.

- The `testloop:*` label of D-10 sits on the pull request and moves with the phase.
- One summary comment on the pull request carries a marker and is edited in place on every change of stage. It names the stage, the round of the budget, each tier's result and the head judged.
- The stage list is closed, so the comment and the machine agree: queued, running tiers, writing tests, fixing, waiting on a person, passed, capped, stopped.
- The existing coverage comment on the issue stays and links to it.

| Alternative | Why not |
|---|---|
| a check run on the head | a check is per head and a required one could block the merge, which the testing phase must not do by itself |
| a new comment per round | the pull request fills with noise and the latest is not obvious |
| the label alone | it says the state and not the round or the tiers |

### D-11. A fix delivered to a session is done by the session, and that is a trust change to decide

Today the model never pushes. The Actions fixer writes a patch and a model-free job lands it with a scoped deploy key.

A `fix` delivered to the implement session means the session edits and pushes to its own `change/<name>` branch, which its environment already allows. That is a different boundary from the loop's.

This design keeps both and chooses by liveness:

- A live session does the round and pushes its own branch.
- With none, the existing fixer and its model-free landing run.
- Rounds count from the same round markers either way, so the cap holds.

**This needs a decision before the tasks are built.** There are two ways to deliver a `fix`.

| Way | Effect |
|---|---|
| the session does the round and pushes | the proposal's wish, and a new trust boundary |
| the session gets the work list and returns a patch, the model-free job lands it | keeps the model-never-pushes rule and loses some of the benefit |

## Risks / Trade-offs

- **The credential may not exist in a CI-usable form.** D-2's spike decides this first. The change is staged so nothing else depends on it.
- **A queued message is not a guaranteed action.** The session may ignore it, be mid-tool, or have ended in a way that still reads alive. D-3's age bound and the session's own comment are the check, and a command with no visible effect is reported by the workflow after a stated wait.
- **A message carries the account owner's authority.** Mitigated by authorizing in the workflow, a closed command list, and context passed only from writers and marked as data.
- **Two echoes can loop.** D-7's sender and author rules are the guard, and the suite enumerates every pair.
- **`@conveyor` pings an organisation.** D-9.
- **The breaking change to keep-going.** One release note and a reply from the conveyor when the old label is placed on a capped testing station, naming the new command.
- **Delivery is fire and forget.** A person sees no result until the session answers, which is accepted. The conveyor's reply says delivered, not done.

## Open Questions

1. Whether a long-lived credential authenticates `--cloud` in CI (spike, first task).
2. What a message to a finished session does (spike).
3. D-11, the push boundary.
4. Whether the mention prefix pings the existing organisation (first task).
