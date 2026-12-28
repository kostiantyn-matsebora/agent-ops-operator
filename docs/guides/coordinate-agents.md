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

The chart-rendered root carries no repository by default — "behaviour only". Give it one through `coordinator.*`, and every `agents[]` entry declaring `workspace: shared` mounts it:

```yaml
coordinator:
  repositories:
    - name: app
      url: https://example.com/app.git
    - name: infra
      url: git@example.com:org/infra.git
      auth: { type: ssh, secretRef: { name: infra-deploy-key } }
  workingDir: app
  persistence:
    workspace:
      claimName: agentops-coordinator-workspace
  toolsets: [agentops-shell]
  mcpConfigs: [agentops-github]
```

{: .ao-callout}
> **Every value here is empty by default.** Leaving the whole block unset renders byte-identical to a chart with no workspace ownership at all.

- **`repositories`/`workingDir`** are the same `RepositoryEntry` shape and
  the same `workingDir` rule an inline capability carries — see "Share a
  workspace" above.
- **`persistence.workspace`** is what makes the root a shareable OWNER. No
  resolvable claim here, and every `workspace: shared` entry fails this
  Coordinator's own `Ready`, naming the entry.
- **`toolsets`/`mcpConfigs` are ADDITIVE**, beyond `agentops-coordinate` and
  the `coordination` MCPConfig — without a shell and a pull-request toolset
  the root can coordinate but cannot commit, push or open a pull request.
- **A shared member needs no `repositories` of its own.** It clones
  nothing, and a `workingDir` on its own capability still resolves — against
  the owner's checkout, not a restated list.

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
