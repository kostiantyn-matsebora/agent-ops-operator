---
title: "Coordinate agents"
permalink: /guides/coordinate-agents/
description: >-
  What a Coordinator is, how its root conversation invokes other agents as
  members instead of wiring one, and the budget and cycle rules that keep a
  composition bounded.

next:
  eyebrow: Reference
  title: Every Coordinator field
  body: >-
    The kind's own spec page — a commented example and every field, in the
    sidebar's CRDs group.
  url: /agent-ops-operator/crds/coordinator/
---

A `Coordinator` wires a composition of agents, each invoked on demand through its own `AgentCapability`. Claims sources and binds channels like a `Pipeline`, plus an `agents[]` list.

{: .ao-callout}
> **Lowers privilege per step.** Each member gets its own profile, tools, identity.

![A Coordinator's root conversation invokes AgentCapabilities as members, and its agent escalates through a channel already open.]({{ '/assets/img/guides/coordinate-agents-light.svg' | relative_url }}){: .ao-diagram}

## Declare a member

An `AgentCapability` is inert until referenced. Declare once, reference from `agents[]`:

```yaml
apiVersion: agentops.dev/v1alpha1
kind: AgentCapability
metadata:
  name: log-analyzer
spec:
  profileRef: { name: log-analyzer-profile }
  toolsets: { refs: [{ name: agentops-observe }] }
  mcpConfigs: { refs: [{ name: k8s-api }] }
```

## Write the Coordinator

```yaml
apiVersion: agentops.dev/v1alpha1
kind: Coordinator
metadata:
  name: k8s-triage
spec:
  signalSourceRefs: [{ name: cluster-events }]
  profileRef: { name: k8s-triage-agent }
  agents:
    - name: log-analyzer
      description: Reads logs, events, usage. Reports crash cause. Cannot change anything.
      capabilityRef: { name: log-analyzer }
    - name: remediator
      description: Restarts or scales a workload. Cannot diagnose on its own.
      capabilityRef: { name: remediator }
  channelRefs: [{ name: telegram }]
  limits: { maxAgents: 5, maxTurns: 20, deadline: 1h }
```

{: .ao-callout}
> **Entries without `description` are refused.** The root reads these to decide which member to invoke.

`channelRefs` binds the thread at creation — visible even if `escalate` is never called.

## Nest a composition

Use `coordinatorRef` instead of `capabilityRef` to nest another Coordinator. No depth limit. Cycles refused at `Ready` and invoke:

```yaml
  agents:
    - name: home-desk
      description: Household coordinator. Operates the house through its members. Cannot act on cluster.
      coordinatorRef: { name: home-triage }
```

## Share a workspace

By default every member gets its own workspace directory, isolated from
every other conversation. Mark an entry `workspace: shared` to mount it on
its workspace OWNER's directory instead — the first ancestor along
`causedBy` that is not itself sharing:

```yaml
  agents:
    - name: backend
      description: Implements the change on the shared tree. Cannot review.
      capabilityRef: { name: backend-developer }
      workspace: shared
      repoContext: omit
```

{: .ao-callout}
> **Split the work into disjoint slices before sharing.** Nothing coordinates
> concurrent writes — two members editing the same path can corrupt it. Hand
> each member a different file or directory, the way you would split work
> across Claude Code subagents.

- **The owner must resolve a workspace claim**, or the Coordinator is
  `Ready=False` naming the entry. An `emptyDir` workspace is per pod and
  cannot be shared.
- **A sharing member gets no init container, no git credential and no clone
  of its own.** The owner's tree is already populated before any member runs.
- **`repoContext: omit` is independent of sharing**, but the two are usually
  set together. Omit it for a member that only needs the shared tree and its
  own task, not the orchestrator's CLAUDE.md, rules, skills or commands.
- **Closing the owner leaves a sharing member's tree mounted and usable.** `/close`
  tears down only the pod, ConfigMap and slot.

See [Security]({{ '/security/' | relative_url }}) for what sharing does not
control.

## The budget

| Limit | Bounds | Enforced |
|---|---|---|
| `maxAgents` | how many agents THIS conversation may invoke | on `invoke` |
| `maxTurns` | how many inputs THIS conversation processes | after each run |
| `deadline` | how long THIS conversation may run | on reconcile requeue |
| `maxMemberTurns` | model turns ONE member may take for ONE task it is handed | by the member's runtime, mid-run |
| `maxParallelMembers` | members working at once | on `invoke` |

Nesting never pools — each nested Coordinator has its own budget.

Two of these behave differently from the rest:

- **`maxMemberTurns` stops one member's run, not the conversation.** The run fails and says it hit the limit, and the coordinator reads that as the member's result. Re-tasking the member starts a fresh count.
- **`maxParallelMembers` refuses, it does not close.** An `invoke` past the cap returns a retryable error (HTTP 409). The coordinator waits for a member to report and invokes again. Re-tasking a member that is already working is never refused.

{: .ao-callout}
> **An unset limit is unlimited.** The chart-rendered Coordinator ships `maxAgents: 10`, `maxTurns: 10`, `maxMemberTurns: 10`, `maxParallelMembers: 5` and `deadline: 2h`. A Coordinator you write yourself carries only the limits you state.

A member also holds a runtime-pod slot of its OWN pool, `maxActiveMembers`
— never the ordinary-conversation pool `maxActiveConversations` caps. A
busy root never starves a member on that account, and the reverse holds too.

## Apply it

```sh
kubectl -n agent-ops apply -f k8s-triage.yaml
```

```powershell
kubectl -n agent-ops apply -f k8s-triage.yaml
```

## Auto-wiring

Set `global.agentops.wiringMode: coordinator` and the chart renders a Coordinator that gathers every enabled bundle's capability under `agents[]`. Also brings up the Coordination bundle so `invoke` works.

### Own a multi-repository workspace

The chart-rendered root carries no repository by default. Give it one through `coordinator.*`, and each `agents[]` entry declaring `workspace: shared` mounts it.

{: .ao-callout}
> **Setting `coordinator.agents` replaces the whole derived roster.** No bundle's agent is merged in, so list every member you want. The reaper's entry is still added when `reaper.enabled`.

1. Apply a capability per member, after the `backend` profile it names. `workingDir` picks the repository the member starts in, with no `repositories` of its own.

```yaml
apiVersion: agentops.dev/v1alpha1
kind: AgentCapability
metadata:
  name: backend-developer
spec:
  profileRef: { name: backend }
  workingDir: infra
```

2. Set the chart values.

```yaml
global:
  agentops:
    wiringMode: coordinator
coordinator:
  repositories:
    - name: app
      url: https://example.com/app.git
    - name: infra
      url: git@example.com:org/infra.git
      auth: { type: ssh, secretRef: { name: infra-deploy-key } }
  persistence:
    workspace:
      claimName: agentops-coordinator-workspace
  toolsets: [agentops-shell]
  agents:
    - name: backend
      description: Implements the change in the infra repository. Cannot review.
      capability: backend-developer
      workspace: shared
      repoContext: load
```

| Key | Does |
|---|---|
| `repositories` | the root's checkout. One repository is cloned into `/workspace` itself, two or more into `/workspace/<name>` |
| `workingDir` | where the ROOT starts, `/workspace` when unset. Needs two or more repositories |
| `persistence.workspace` | `claimName` names an existing claim. `volumeName` makes the chart render one on that volume. Unset takes the release default |
| `toolsets`, `mcpConfigs` | added beyond the coordination reach |
| `agents[].workspace` | `shared` mounts the root's checkout, `own` is the default |
| `agents[].repoContext` | `load` (default) reads the start repository's `CLAUDE.md` and rules, `omit` reads none |

- **A shared member's `workingDir` must name one of the root's repositories**, and the root must check out two or more. The `invoke` is refused otherwise.
- **The claim has to be mountable by every pod that shares it**, so `ReadWriteMany` across nodes.

### The git credential

- **The Secret lives in the conversations namespace**, with key `sshKey` for `ssh` or `token` for `https`.
- **It only clones.** The init container reads it, and no agent container ever does, the root's included.
- **A shared member gets no init container and so no credential.**
- **The root cannot `git push` to a private repository with it.** Publishing needs an MCP server holding its own credential, bound through `coordinator.mcpConfigs` and a toolset. `agentops-shell` alone gives the root local commits.

## Turn on the verbs

{: .ao-callout}
> **`coordination.enabled` must be `true`** or every invoke fails. See [Installation]({{ '/installation/#enable-a-bundle' | relative_url }}).

Bind `agentops-coordinate` on the root's capability:

```yaml
spec:
  toolsets: { refs: [{ name: agentops-coordinate }] }
  mcpConfigs: { refs: [{ name: aops-coordinate }] }
```

The token unlocks `invoke` against THIS Coordinator's `agents[]` only.

## Self-heal: the reaper

Set `reaper.enabled: true` to ship an hourly survey agent that re-invokes domain members to check if open roots can close. Off by default.

## Verify

Check `Ready=True` and that every `agents[]` entry resolves:

```sh
kubectl -n agent-ops get coordinator k8s-triage \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")]}'
```

```powershell
kubectl -n agent-ops get coordinator k8s-triage `
  -o jsonpath='{.status.conditions[?(@.type==\"Ready\")]}'
```

The message names the first entry that fails to resolve.

## What comes next

1. **[Give your agent tools]({{ '/guides/toolsets/' | relative_url }})** — bind toolsets and MCP servers on each member.
2. **[Every Coordinator field]({{ '/crds/coordinator/' | relative_url }})** — the full shape of the kind.
