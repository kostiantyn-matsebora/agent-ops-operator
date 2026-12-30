---
title: Coordinator
permalink: /crds/coordinator/
kind: coordinator
description: >-
  Every spec field of the Coordinator kind — wiring for a composition, a
  capability plus the agents its root conversation may invoke.
---

A `Coordinator` is wiring for a composition: its own capability plus the
named `agents[]` its root conversation may invoke, bounded by per-level
limits.

Like a `Pipeline` it claims sources and binds channels — and only the
uncaused root ever reaches a human channel.

## Spec, at a glance

<!-- generated: crd-example kind=Coordinator name=k8s-triage -->
```yaml
apiVersion: agentops.dev/v1alpha1
kind: Coordinator
metadata:
  name: k8s-triage
spec:
  agentFile:                                # agentFile names the agent definition file by its location, taking …
    path: <path>
  agents:                                   # agents this Coordinator's own conversation may invoke
  - description: <description>
    name: <name>
  capabilityRef:                            # agentRef (`capabilityRef` in JSON) names an AgentCapability holding …
    name: <name>
  channelRefs:                              # the surfaces a ROOT conversation this Coordinator opens binds at …
  - name: <name>
  icon: <icon>                              # how this object is RECOGNISED in a list of them
  limits:                                   # limits bounds this Coordinator's own conversation tree
    deadline: <deadline>
    maxAgents: 1
    maxMemberTurns: 1
    maxParallelMembers: 1
    maxTurns: 1
  maxTurnsPerRun: 1                         # the ceiling on the model turns of ONE run of this capability's …
  mcpConfigs:                               # MCPConfigs binds MCPConfig CRs supplying this capability's MCP …
    refs:
    - name: <name>
  persistence:                              # persistence declares WHERE this capability's conversations keep their …
    context:
      accessModes:
      - <accessMode>
      claimName: <claimName>
      size: <size>
      storageClassName: <storageClassName>
      volumeName: <volumeName>
    workspace:
      accessModes:
      - <accessMode>
      claimName: <claimName>
      size: <size>
      storageClassName: <storageClassName>
      volumeName: <volumeName>
  profileRef:                               # the agent this capability answers as
    name: <name>
  repositories:                             # repositories lists every repository this capability's conversations …
  - name: name
    url: <url>
  runtimeRef:                               # runtimeRef selects the AgentRuntime executing this capability's …
    name: <name>
  serviceAccountName: <serviceAccountName>  # the identity the runtime executes under, OVERRIDING the AgentRuntime's …
  signalSourceRefs:                         # the sources this Coordinator claims, exactly as a Pipeline's own — …
  - name: <name>
  toolsets:                                 # toolsets binds MCPToolset CRs contributing to the allowlist of this …
    refs:
    - name: <name>
  workingDir: <workingDir>                  # workingDir names a Repositories entry this capability's conversations …
```
<!-- /generated -->

One shape or the other: `capabilityRef` and the inline capability fields
are mutually exclusive by CEL. The sketch above shows both — a real CR
carries one.

**`agents[].workspace: shared` and `agents[].repoContext: omit` narrow a
member, not widen it.** Choose `shared` when a member needs to read or edit
files a sibling or the root already produced — a reviewer checking a
backend member's diff, say.

Choose `omit` alongside it when that member should see only the shared tree
and its own task, not the orchestrator's CLAUDE.md, rules, skills or
commands. Neither field is a privilege grant. Tools and identity still come
from the referenced capability, never from the entry.

See [Coordinate agents]({{ '/guides/coordinate-agents/#share-a-workspace' |
relative_url }}) for a worked example.

**`repos` and `subPath` narrow a `shared` entry further, to less than the
owner's whole tree.** They are mutually exclusive, and both require
`workspace: shared`.

| Field | The member sees |
|---|---|
| `repos` | only the named repositories, each at `/workspace/<name>` |
| `subPath` | only that one sub-directory of the owner's tree, at `/workspace` |
| neither | the owner's whole tree, as before either field existed |

An unknown `repos` name, or a `workingDir` the selection excludes, fails
`Ready` and names the entry.

## Every field

<!-- generated: crd-fields kind=Coordinator -->

| Field | Type | Required | Meaning |
|---|---|---|---|
| `agentFile` | `object` |  | AgentFile names the agent definition file by its location, taking precedence over both the profile's AgentFile and its Agent name form when set. |
| `agentFile.path` | `string` | **yes** | Path to the file, relative to Repo's root. |
| `agentFile.repo` | `string` |  | Repo names the `repositories[]` entry holding the file. |
| `agents` | `[]object` |  | Agents this Coordinator's own conversation may invoke. |
| `agents[].description` | `string` | **yes** | Description tells the COORDINATING AGENT what this entry IS and can do — its purpose and reach, what it cannot do, and what to hand it — so that a person's instruction matches it as readily as a signal does. |
| `agents[].name` | `string` | **yes** | How the `invoke` verb addresses this entry — unique within the Coordinator, never a Kubernetes identifier. |
| `agents[].capabilityRef` | `object` |  | CapabilityRef names the AgentCapability this entry invokes as an ordinary member — one with no `agents[]` of its own. |
| `agents[].capabilityRef.name` | `string` | **yes** | Name of the referenced object. |
| `agents[].coordinatorRef` | `object` |  | CoordinatorRef names another Coordinator this entry invokes AS A MEMBER. |
| `agents[].coordinatorRef.name` | `string` | **yes** | Name of the referenced object. |
| `agents[].repoContext` | `string` |  | RepoContext declares whether this entry's member loads the checkout's repository context (`load`, the default) or none of it (`omit`). One of `load`, `omit`. Defaults to `load`. |
| `agents[].repos` | `[]string` |  | Repos narrows a `workspace: shared` member to specific repositories of its workspace owner. |
| `agents[].subPath` | `string` |  | SubPath narrows a `workspace: shared` member to one sub-directory of its workspace owner's tree, mounted at `/workspace` in place of the owner's whole tree. |
| `agents[].workspace` | `string` |  | Workspace declares whether this entry's member gets its OWN workspace directory (`own`, the default) or mounts its workspace OWNER's claim and `subPath` instead of resolving its own (`shared`). One of `own`, `shared`. Defaults to `own`. |
| `capabilityRef` | `object` |  | AgentRef (`capabilityRef` in JSON) names an AgentCapability holding the coordinating agent's capability INSTEAD of inlining it above — mutually exclusive with the inline fields by CEL. |
| `capabilityRef.name` | `string` | **yes** | Name of the referenced object. |
| `channelRefs` | `[]object` |  | The surfaces a ROOT conversation this Coordinator opens binds at creation — reached only when the root escalates, and never bound by a caused member. |
| `channelRefs[].name` | `string` | **yes** | Name of the referenced object. |
| `icon` | `string` |  | How this object is RECOGNISED in a list of them. |
| `limits` | `object` |  | Limits bounds this Coordinator's own conversation tree. |
| `limits.deadline` | `string` |  | How long after creation this Coordinator's own conversation may run after each root input before it escalates `budget-exceeded`. |
| `limits.maxAgents` | `integer` |  | The ceiling on how many agents this Coordinator's own conversation may invoke over its lifetime (`status.budget.agentsInvoked`). |
| `limits.maxMemberTurns` | `integer` |  | The ceiling on the model turns ONE member may take for ONE task this Coordinator's conversation hands it. |
| `limits.maxParallelMembers` | `integer` |  | The ceiling on how many members may be working at once for this Coordinator's conversation. |
| `limits.maxTurns` | `integer` |  | The ceiling on `status.budget.turns`. |
| `maxTurnsPerRun` | `integer` |  | The ceiling on the model turns of ONE run of this capability's conversations. |
| `mcpConfigs` | `object` |  | MCPConfigs binds MCPConfig CRs supplying this capability's MCP servers, overlaid per server key in ref order (later wins). |
| `mcpConfigs.refs` | `[]object` | **yes** | Applied in order: MCP server keys are overlaid with the later ref winning a collision. |
| `mcpConfigs.refs[].name` | `string` | **yes** | Name of the referenced object. |
| `persistence` | `object` |  | Persistence declares WHERE this capability's conversations keep their state — the CONTEXT volume and the WORKSPACE volume, independently. |
| `persistence.context` | `object` |  | A conversation's accumulated context, the thing `runtimeContextId` is a handle into. |
| `persistence.context.accessModes` | `[]string` |  | AccessModes for that claim. |
| `persistence.context.claimName` | `string` |  | A PersistentVolumeClaim that ALREADY EXISTS. |
| `persistence.context.size` | `string` |  | Size requested by the claim the manager renders for VolumeName. |
| `persistence.context.storageClassName` | `string` |  | StorageClassName on that claim. |
| `persistence.context.volumeName` | `string` |  | A PersistentVolume the manager renders a claim on, bound to that volume by name with an EXPLICIT empty storage class — which is what disables dynamic provisioning. |
| `persistence.workspace` | `object` |  | The repository checkout, one subdirectory per conversation. |
| `persistence.workspace.accessModes` | `[]string` |  | AccessModes for that claim. |
| `persistence.workspace.claimName` | `string` |  | A PersistentVolumeClaim that ALREADY EXISTS. |
| `persistence.workspace.size` | `string` |  | Size requested by the claim the manager renders for VolumeName. |
| `persistence.workspace.storageClassName` | `string` |  | StorageClassName on that claim. |
| `persistence.workspace.volumeName` | `string` |  | A PersistentVolume the manager renders a claim on, bound to that volume by name with an EXPLICIT empty storage class — which is what disables dynamic provisioning. |
| `profileRef` | `object` |  | The agent this capability answers as. |
| `profileRef.name` | `string` | **yes** | Name of the referenced object. |
| `repositories` | `[]object` |  | Repositories lists every repository this capability's conversations check out — the SAME shape and resolution rule AgentProfileSpec.Repositories carries: a non-empty list here REPLACES the profile's, never merging (multi-repo-workspace). |
| `repositories[].name` | `string` | **yes** | This entry's identity within the list — a DNS label, and the list's map key, so the API server itself refuses two entries sharing one name. |
| `repositories[].url` | `string` | **yes** | URL of the repository to check out, in any form git understands (ssh://, git@host:path, https://). |
| `repositories[].auth` | `object` |  | RepoAuth references credentials for a (possibly private) git repository. |
| `repositories[].auth.secretRef` | `object` | **yes** | SecretRef points to a Secret holding either key `sshKey` (type=ssh, private deploy key) or key `token` (type=https, a PAT, with an optional `username`). |
| `repositories[].auth.secretRef.name` | `string` | **yes** | Name of the referenced object. |
| `repositories[].auth.type` | `string` | **yes** | RepoAuthType selects the git auth mechanism. One of `ssh`, `https`. |
| `repositories[].keepGit` | `boolean` |  | KeepGit keeps the `.git` directory after the clone. Defaults to `true`. |
| `repositories[].ref` | `string` |  | Branch, tag or commit to check out. Defaults to `main`. |
| `runtimeRef` | `object` |  | RuntimeRef selects the AgentRuntime executing this capability's conversations. |
| `runtimeRef.name` | `string` | **yes** | Name of the referenced object. |
| `serviceAccountName` | `string` |  | The identity the runtime executes under, OVERRIDING the AgentRuntime's own `serviceAccountName`. |
| `signalSourceRefs` | `[]object` |  | The sources this Coordinator claims, exactly as a Pipeline's own — shareable, so a Pipeline and a Coordinator may claim the same source without conflict. |
| `signalSourceRefs[].name` | `string` | **yes** | Name of the referenced object. |
| `toolsets` | `object` |  | Toolsets binds MCPToolset CRs contributing to the allowlist of this capability's conversations, plus the mode composing them with what the AGENT'S OWN DEFINITION declares (merge unions, overwrite replaces). |
| `toolsets.refs` | `[]object` | **yes** | Applied in order: tool lists concatenate with dedup, the first occurrence keeping its position. |
| `toolsets.refs[].name` | `string` | **yes** | Name of the referenced object. |
| `toolsets.mode` | `string` |  | Mode composes this binding's tools with the agent definition's: merge unions them (the agent keeps what it declared, the wiring adds), overwrite passes the wiring's alone (the agent's declaration does not apply to this route). One of `merge`, `overwrite`. Defaults to `merge`. |
| `workingDir` | `string` |  | WorkingDir names a Repositories entry this capability's conversations start in, instead of the workspace root — same rule as AgentProfileSpec.WorkingDir. |

<!-- /generated -->

With none declared, a `Coordinator` wears the kind's default icon,
`aops:coordinator`.

One example, one table — the composition worked end to end is the
[Coordinate agents]({{ '/guides/coordinate-agents/' | relative_url }}) guide.
