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
| populated workspace | `/workspace` holds the resolved repositories, cloned by an init container before the runtime starts, with no git credential in the harness container |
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

### Requirement: CONVO_ID carries the conversation's identity

The `CONVO_ID` environment variable SHALL carry the conversation's `ID`
(`conversation-identity`), and SHALL NOT carry its name.

The `input-consumer` SHALL treat the value as OPAQUE. It is carried, compared
for equality and passed to `GET /work` as the `convo` parameter. It is never
parsed and never shown to a person as a name. The runtime itself SHALL NOT
read `CONVO_ID`, having no party to `GET /work` at all.

The manager SHALL resolve the `convo` parameter by `ID`. A value that is the
`ID` of no live conversation SHALL be refused with an error naming that
reason. It SHALL NOT be retried as a name.

The pod's own name, `POD_NAME`, is unchanged and is not the conversation's
identity.

#### Scenario: The runtime polls with the identity

- **WHEN** a runtime pod starts for a conversation named `alert-node-down-ns-2`
- **THEN** `CONVO_ID` holds that conversation's `ID` and the `input-consumer`'s
  `GET /work` sends it as `convo`

#### Scenario: A pod of a deleted conversation is refused

- **WHEN** a runtime pod survives its conversation's deletion and the
  `input-consumer` polls with the old `ID` after a new conversation took the
  same name
- **THEN** the manager refuses the poll with a reason naming the unknown
  conversation, and hands it none of the new conversation's work

#### Scenario: A runtime that treats the value as opaque needs no change

- **WHEN** a conformant runtime is run against a manager that sends the `ID`
- **THEN** it conforms unchanged, having never read `CONVO_ID` itself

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
