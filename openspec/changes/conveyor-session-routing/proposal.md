## Why

The conveyor drives a change with labels. Two things about that are wrong today.

1. **A command to a session starts a stranger.** Every label that reaches a model fires a NEW session. The routine fire API and the GitHub trigger never reuse one. A person who watched an implement session build a change, then places `conveyor:fix`, gets a fresh session that has read none of it. The session that holds the context sits idle.
2. **The testing phase is not a command surface.** It is a station the workflow fires. A person cannot start, stop or extend it by name. Its rounds share `conveyor:keep-going` with the fixing loop, and one label extends whichever budget is spent. The two loops cannot be steered apart.

A third gap sits beside them. A label is the only way to give an instruction. Dependabot takes `@dependabot rebase` in a comment, and a comment is where a person already is when they decide.

The platform now documents the missing half. `claude -p "<message>" --cloud <session-id>` queues a follow-up into a running cloud session, "from a CI script". So a command can reach the session that holds the context.

## What Changes

- **The testing phase gets its own commands and its own loop state.** `conveyor:test` starts it, and it has its own keep-going, stop and restart commands. Its labels live on their own `testloop:*` prefix, apart from the fixing loop's `loop:*` labels.
- **Every command reaches the session that holds the context.** A label or a comment command, delivered by a workflow, is posted into the existing implement or test session of that change. It is posted only when the change was started remotely and the session is still alive.
- **The correlation is stored on GitHub.** Each session fired for a change is recorded against its tracking issue and its pull request, with its station and its id. A command reads that record. A session that is gone is detected and reconciled, never assumed.
- **A command can be a comment.** `@conveyor <command>` on an issue or a pull request does what the label does. The same decision function answers for both, and only write access may give one.
- **BREAKING:** `conveyor:keep-going` extends the fixing loop only. The testing phase has its own keep-going. A reply names the new command when the old label is placed on a capped testing station.
- **A command that finds no live session falls back.** The fixing loop's existing Actions fixer and a fresh routine fire stay the path, so nothing depends on a session surviving.

## Capabilities

### New Capabilities

- `conveyor-session-routing`: the record binding a change's issue and pull request to its remote sessions, how a command is delivered to one, how liveness is read, and what happens when it is gone.
- `conveyor-commands`: the `@conveyor` comment grammar, who may give a command, and the one decision that a label and a comment command both ask.

### Modified Capabilities

- `conveyor-lifecycle`: a command is a label or a comment and both reach one decision. A label or command is delivered to the existing session when one is alive, and only otherwise starts or falls back. The one-label `conveyor:keep-going` rule becomes per loop.
- `conveyor-testing`: the testing phase is started, stopped, extended and restarted by its own explicit commands and has its own loop state. Its budget is no longer extended by the fixing loop's label.
- `remote-change-sessions`: a fire is recorded as a session binding, and a session is addressed by its stored id for later commands.

## Impact

| Area | What moves |
|---|---|
| `.github/scripts/conveyor.py` | new events and states for the test loop, the command decision, the delivery decision. `conveyor.test.py` enumerates them |
| `.github/scripts/` | a delivery program (post to a session), a binding reader and writer, a comment-command parser. Each is an adapter that decides nothing |
| `.github/workflows/` | a comment trigger beside the label triggers, a delivery step in the label workflows |
| `.github/conveyor-model/` | `labels.yaml` and `workflows.desired.yaml` gain the test prefix, the command triggers and the binding |
| `.github/routines/` | the implement and test routines read the messages posted to them. They never write the binding, the firing workflow alone does |
| Secrets and variables | the repository secret `CONVEYOR_CLOUD_TOKEN` for `--cloud` delivery, read by the delivery step alone. Its form is settled by the first task's spike |
| `.claude/rules/worktree-delivery.md`, `remote-session.md`, `gotchas.md` | the command table, the session routing, the new failure modes |

**Documents this change makes untrue, both halves.**

- Reference docs: `CONTRIBUTING.md` (the label and command table), the two conveyor diagrams under `docs/diagrams/`, `docs/CHANGELOG.md`.
- Adopter site: `docs/getting-started.md` and `docs/introduction.md` only where they mention the conveyor. The change names them in its documentation section and states "not applicable" for any the grep shows are silent.

**Not changed.** The label-minting rule stands. A program carries or consumes a grant and never mints one. `conveyor.py` stays the only place that decides.
