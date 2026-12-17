## MODIFIED Requirements

### Requirement: The specification states both parties

The specification SHALL state the manager's provisions and the runtime's
obligations as two named sections, each exhaustive for its party.

The manager's provisions SHALL include at least:

| Provision | Content |
|---|---|
| one pod per conversation | the manager creates one runtime pod per conversation and owns its lifecycle |
| serial dispatch | one inflight work unit per conversation, never two |
| the input-consumer | every pod runs one `input-consumer` container that claims, renews, times out and reports, the same for every runtime |
| context restoration | where the deployment checkpoints context, durable context is restored before `GET /ready` answers, and the `input-consumer` makes no `GET /work` before it |
| checkpoint ordering | the context is checkpointed before the host reports a run `completed`, so a recorded handle always names persisted context |
| start-deadline reaping | a pod that never starts is reaped at a deadline, freeing its admission slot |
| populated workspace | `/workspace` holds the resolved repositories, cloned by an init container before the runtime starts, with no git credential in the agent container |
| start directory and agent file | the directory the agent starts in, and the absolute path of the resolved agent file when one is declared |
| environment | every variable in the environment table |

The runtime's obligations SHALL include at least: serve the run API on loopback (`POST /run`, `GET /run/{runId}`, `POST /run/{runId}/cancel`, `GET /ready`, `POST /shutdown`), execute the unit in the start directory, compose the tool allowlist as `toolsMode` directs, and return the completion report within the bounds.

A runtime SHALL NOT poll the manager, SHALL NOT heartbeat, and SHALL NOT decide its own idle exit. A runtime built on the shared `runtime-host` library writes only a harness.

**Repository checkout is neither party's obligation at run time.** An init
container of the `workspace-sync` capability populates `/workspace`
before the runtime starts. A runtime SHALL NOT clone, SHALL NOT read a git
credential and SHALL NOT expect `REPO_URL`, `REPO_REF` or any `GIT_*`
variable, all removed from the runtime contract.

#### Scenario: The checkout obligation is looked up

- **WHEN** a reader asks which party puts the repositories at `/workspace`
- **THEN** the specification names the workspace-sync init container as the party that clones them
- **AND** no page claims the runtime or the manager checks a repository out

#### Scenario: A continuation is promised

- **WHEN** a work unit carries a `runtimeContextId` in a deployment that
  checkpoints context
- **THEN** the specification guarantees the durable context was restored
  before `GET /ready` answered, and the `input-consumer` made no `GET /work`
  before then, so the handle names context the runtime can reach

## ADDED Requirements

### Requirement: A runtime serves the run API instead of polling
A runtime SHALL serve the run API of the `runtime-host` capability and SHALL NOT
call `GET /work` or `POST /work/done`. The `input-consumer` container is the
only caller of the manager's work endpoints in a runtime pod.

The contract's major version SHALL be raised, because a runtime built for the
earlier version polls and is refused by the manager. The change log SHALL carry
the upgrade steps, including the container rename from `worker` to `harness`.

#### Scenario: An old polling runtime is refused by name
- **WHEN** a runtime that polls calls `GET /work` without a `consumer`
- **THEN** the manager answers `400` naming the contract version and no input is run twice

#### Scenario: A third party builds on the host or serves the API itself
- **WHEN** a runtime author reads the specification
- **THEN** the specification names the run API and its conformance checklist, and the shared library is how this repository's own runtimes meet it
