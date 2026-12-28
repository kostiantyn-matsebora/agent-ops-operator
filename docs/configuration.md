# Configuration reference

Every value the chart takes, in full. **[Installation](https://kostiantyn-matsebora.github.io/agent-ops-operator/installation/)
is the page to start from** — it covers installing, wiring a route and the
handful of values most installs set. This page is what you read when you need
the rest.

For the exhaustive value list the chart itself carries:

```sh
helm show values oci://ghcr.io/kostiantyn-matsebora/charts/agent-ops-operator
```

```powershell
helm show values oci://ghcr.io/kostiantyn-matsebora/charts/agent-ops-operator
```

## Namespaces

The conversations namespace is set once, before install — see
[Installation](https://kostiantyn-matsebora.github.io/agent-ops-operator/installation/#namespaces).
Switching it later is a migration, not a `helm upgrade`.

| Key | Default | Consequence |
|---|---|---|
| `global.agentops.conversationNamespace` | `agent-ops-conversations` | where runtime pods, their claims and the runtime accounts live. The release namespace gives the single-namespace layout |
| `global.agentops.createConversationNamespace` | `true` | the chart creates the namespace and keeps it on uninstall. `false` when you made it yourself |

## Where the platform pods run

One value places every platform pod, the ones this release runs outside the
conversations namespace: the manager, NATS, the Telegram gateway and every MCP
server.

| Key | Default | Consequence |
|---|---|---|
| `global.agentops.platformNodeSelector` | `{}` | a `nodeSelector` for every platform pod. Empty adds nothing |
| `<component>.nodeSelector` | `{}` | that component's own. A non-empty value **replaces** the platform one for that component, it is not merged with it |

The own keys are `nodeSelector` (the manager), `nats.nodeSelector`,
`commandbus.nodeSelector`, `telegram.router.nodeSelector`,
`kubernetes.mcpServers.nodeSelector`, `prometheus.mcpServers.nodeSelector`,
`pulse.mcpServer.nodeSelector` and `home-assistant.adminMcpServer.nodeSelector`.

Runtime pods, housekeeping and the context probe run beside the conversations
and are placed by the runtime's own `nodeSelector`, never by this value. Adapters,
signals and the console are built by the manager from their own resources and
are not placed by it either.

Check that a node carries the label before setting it. A selector nothing
matches leaves every platform pod `Pending`.

## Storage

The access mode and storage class are set once, before install — see
[Installation](https://kostiantyn-matsebora.github.io/agent-ops-operator/installation/#storage).
Everything else here is a `helm upgrade` away.

| Key | Default | Consequence |
|---|---|---|
| `persistence.context.enabled` | `true` | off means conversations never keep context |
| `persistence.context.size` | `5Gi` | the accumulated context of every conversation |
| `persistence.workspace.enabled` | `false` | on keeps uncommitted agent work across a pod restart |

**Turning context off is a supported configuration.** Conversations then answer
each message fresh and say so, and nothing else needs changing to match.

**A `workspace: shared` Coordinator entry needs the workspace claim on
`ReadWriteMany`.** See [Installation](https://kostiantyn-matsebora.github.io/agent-ops-operator/installation/#storage)
for the access-mode decision, and [Coordinate agents](https://kostiantyn-matsebora.github.io/agent-ops-operator/guides/coordinate-agents/#share-a-workspace)
for the field itself.

### Pointing a volume at storage the chart did not create

**Both volumes accept all three forms:**

| Form | Key | The chart |
|---|---|---|
| a claim you already made | `existingClaim` | renders no claim, references yours |
| a `PersistentVolume` by name | `volumeName` | renders a claim bound to it |
| a `PersistentVolume` by label | `selector` | renders a claim carrying that selector |

**Naming a volume is not enough on its own.** A claim binds to a pre-created
volume only when it declines a storage class. An absent `storageClassName`
is filled in by the cluster's default instead, provisioning a second volume.

`-` is how a claim declines a class:

| `storageClassName` | Renders |
|---|---|
| undefined or empty | no field — the cluster's default provisioner |
| `-` | `storageClassName: ""` — no class, bind to a pre-created volume |
| a name | that class |

```yaml
persistence:
  context:
    volumeName: agentops-context-pv
    storageClassName: "-"
```

> **`-` is for a volume you made by hand, not for a retained one**
>
> A dynamically provisioned volume keeps its `storageClassName` forever, so a
> claim asking for `""` against one is refused with `VolumeMismatch:
> storageClassName does not match` and sits `Pending`, which looks exactly like
> a missing provisioner.
>
> Name the class the volume already carries:
>
> ```sh
> kubectl get pv <name> -o jsonpath='{.spec.storageClassName}'
> ```
>
> ```powershell
> kubectl get pv <name> -o jsonpath='{.spec.storageClassName}'
> ```
>
> A claim's spec is immutable, so a wrong first attempt needs the claim deleted
> rather than another `helm upgrade`.

**The chart never renders a `PersistentVolume`.** Create it yourself — a
node-affine `local` PV is the usual answer on a cluster with no dynamic
provisioner.

### Per-route storage

**Persistence is wiring**, so a route declares its own beside the tools it
grants and the account it runs as. Leave it out and the route takes the
release-wide volumes above, which is what nearly every install wants.

```yaml
pipelines:
  - name: k8s-ops
    profile: k8s-engineer
    contextClaim: k8s-ops-context      # a claim that already exists
  - name: ha-ops
    profile: ha-engineer
    contextVolume: pv-ha-context       # a PersistentVolume the MANAGER
                                       # renders a claim on
```

| Key | Who renders the claim |
|---|---|
| `contextClaim` / `workspaceClaim` | nobody — it already exists |
| `contextVolume` / `workspaceVolume` | **the manager**, as `agentops-<route>-<volume>` |
| `contextSize` / `workspaceSize` | shapes that rendered claim |

**Naming both a claim and a volume is refused by the API server.** They decide
who creates the claim, so both is two answers rather than a preference.

**Two routes on one `AgentRuntime` can keep their state on different volumes.**

> **A claim the manager creates OUTLIVES the route.** It carries no ownerRef and
> the manager holds no `delete` verb on claims, so deleting a Pipeline never
> deletes the accumulated context of the conversations it started. Removing it
> is yours to do deliberately:
>
> ```sh
> kubectl -n agent-ops delete pvc agentops-<route>-context
> ```
>
> ```powershell
> kubectl -n agent-ops delete pvc agentops-<route>-context
> ```

### Surviving a damaged volume

A shared volume's filesystem can be corrupted by a node reboot, and the storage
layer will still call it healthy — it replicates blocks and cannot see a
filesystem.

Three settings limit what that costs, and they are independent.

| Key | Default | What it does |
|---|---|---|
| `claude.contextSync.paths` | the reference runtime's paths — **on** | moves the live context to pod-local storage, leaving a snapshot on the volume |
| `rbac.drainAware` | `false` | releases idle agent pods from a cordoned node, so the filesystem unmounts before the reboot |
| `contextProbe.enabled` | `false` | hourly mount probe, so a damaged idle volume is found in an hour rather than at next use |

`contextSync` is the one that matters most, and it is the one that ships on. The
agent container gets ephemeral storage and **no mount of the durable volume at
all** — so a run already going survives the volume failing underneath it.

It needs `paths`, because only the runtime knows where its backend keeps
context. The bundle that ships the reference runtime states them, beside that
runtime's image and credential:

```yaml
claude:
  contextSync:
    paths: [".claude/projects/-workspace/**"]
```

**Not in `global.agentops.runtimeDefaults`.** An include list is one vendor's
filesystem layout, so another backend replaces the paths with its own, in the
same section that carries its image and credential. Clearing them gives that
runtime the volume mounted directly, as before this existed.

**The cost, paid on every conversation.** `$HOME` is pod-local in this
mode, so it is not only transcripts that live there — caches, tool state and
anything else the agent writes home are node ephemeral storage now, and they die
with the pod:

| Key | Default | Consequence |
|---|---|---|
| `global.agentops.runtimeDefaults.contextSync.liveSizeLimit` | `4Gi` | per conversation, on the node running it. Empty is unbounded, which is Kubernetes' own default |

Budget node ephemeral storage for `(maxActiveConversations + maxActiveMembers)
× this`, and raise it before a run that checks out something large evicts
itself. Both pools can hold pods at once, so both count toward the total.

`rbac.drainAware` costs the manager its only cluster-scoped permission — reading
nodes. It shrinks the window in which a reboot can corrupt the volume. It does
not close it.

### Silence means no power

**A Pipeline that names no `serviceAccountName` runs as the floor account, and
nothing is ever bound to it.** That agent can do nothing in the cluster. It
reaches only what its toolsets and MCP servers give it.

**Acting power is something a route opts into, by name:**

```yaml
rbac:
  runtime:
    serviceAccounts:
      - name: agentops-runtime-acting
        clusterRoles:           # rules you wrote, and a reviewer can read
          - name: workloads
            rules:
              - apiGroups: ["apps"]
                resources: ["deployments"]
                verbs: ["get", "list", "patch"]

pipelines:
  - name: k8s-observe
    profile: k8s-engineer
    toolsets: [agentops-observe, k8s-observability]
    # names no account, so it gets the floor and no cluster power

  - name: k8s-operate
    profile: k8s-engineer
    toolsets: [agentops-observe, k8s-observability, k8s-admin, agentops-websearch]
    serviceAccountName: agentops-runtime-acting
```

**This is a deliberate break.** A Pipeline used to inherit whatever the release
granted, so a route held cluster power by not typing a field.

- **The parent always renders the floor**, bound to nothing, whatever else you
  configure. That is what keeps it NAMEABLE to take one route back to nothing on
  an install whose inherited default carries rights.
- **Each bundle renders the accounts its own routes need**, scoped to what those
  routes do. `home-assistant` renders two with no Kubernetes RBAC at all, because
  neither of its routes touches the Kubernetes API.
- **`rbac.runtime.serviceAccounts`** is where you declare your own.
- **A name nothing backs fails at pod admission**, saying which account.

### The grant is cluster-wide

**Every rule applies in every namespace, including this release's own.** There
is no namespace list, and a namespace created tomorrow is covered immediately.

What keeps that from exposing anything is **omission, not scope**:

| Never granted | So |
|---|---|
| `agentops.dev` | Conversations, Pipelines and profiles are unreadable everywhere |
| `secrets` | no credential is readable through RBAC |
| `clusterroles` | an agent cannot map which identity is worth attacking |

No component in this release logs message content, so the pod logs an agent can
read carry no conversation text. What it gains in the operator's namespace is
pod names and specs, Services, events and the compiled MCP ConfigMaps.

> **Under `full` an agent can also restart or delete those pods** — the manager
> and the adapters included. It can disrupt its own supervisor.

**Namespaced Roles were tried and reverted.** RBAC cannot express "everywhere
except", so bounding an agent meant an allow-list: one binding per namespace per
account, 224 objects on a 28-namespace cluster, and every new namespace
invisible to the agent until someone edited values and redeployed.

### `allowPodExecution` — read this before turning it on

> **No `secrets` verb is not the same as cannot read Secrets.** The **kubelet**
> resolves a Secret when it builds a pod. An agent that can create a pod
> mounting one, or exec into a pod that already has one, reads the value having
> never asked the API server for a Secret.

Verified against the shipped role on a live cluster: pod created, pod log read,
secret value returned, with all seven `secrets` verbs denied throughout.

**So the flag is off by default**, and it gates every write that produces or
enters a pod — `pods: create`, `pods/exec`, and create/update/patch on
Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and CronJobs. It is
the boundary that keeps Secrets genuinely out of reach.

**Gating only `pods: create` would close nothing.** `kubectl create job`
produces a pod just as well, and patching a Deployment edits a pod template.

**With it off an agent is still an operator.** It reads what it is scoped to,
scales, restarts, evicts, cordons, deletes workloads, and creates or edits
ConfigMaps, Services, Ingresses, NetworkPolicies, PDBs, HPAs and PVCs. What it
cannot do is run new code.

**Turn it on only if you accept the agent reading every Secret in the
cluster.** The grants are cluster-wide, so that is the scope.

**Three walls move on that one value, and the third is what the agent is
told.** The route account's rules and the kubernetes bundle's MCP server
role are the two RBAC walls.

Neither is visible from the agent's tool list. The server advertises the
workload-patch tool whatever the gate says, and the API server refuses it
one hop later.

So with the gate off, the bundle's `k8s-engineer` role ends with a paragraph
naming the withheld workload kinds and what it can still do, and suggesting
that the operator makes the edit.

Asked to change a Deployment, the agent declines with that reason instead of
trying and reporting an RBAC refusal.

The text is `kubernetes.profile.podExecutionWithheldPrompt`. Set it to `""`
to leave it out. One profile, not two — a profile picked by hand to match
the value would drift the first time it was flipped.

With the gate on, `podExecutionAllowedPrompt` replaces it instead — the
other side of the same paragraph, naming pod-exec as the way into a
workload with no dedicated tool of its own. `""` leaves it out either way.

**Turning it on also gives the `kubernetes` bundle's acting route a local
shell** (`agentops-shell`), beside its `k8s-admin` and `agentops-websearch`
toolsets — narrower than the `pods/exec` grant this flag already carries.
The observing route never gets it, whatever this flag is set to.

### What the roles grant

Every grant is a role this chart writes out — no `cluster-admin`, and no
built-in `view`, `edit` or `admin`. Read them in
`chart/templates/_helpers.tpl`: `runtimeReadRules` and `runtimeWriteRules`. They are plain lists, so every verb is readable without resolving an
aggregated role.

| Grant | Covers |
|---|---|
| **Reads** | pods and their logs, services, endpoints, ConfigMaps, PVCs, events, workloads, ingresses, PDBs, HPAs, nodes, namespaces, storage classes, CRDs, node metrics, `nodes/proxy` for kubelet stats, and `roles`/`rolebindings` so an agent can explain a `Forbidden` |
| **Writes** | delete or evict a pod, scale, cordon a node, delete a workload, and create or edit ConfigMaps, Services, Ingresses, NetworkPolicies, PDBs, HPAs, PVCs |
| **Gated writes** | create or patch a pod, `pods/exec`, and create or patch a workload — only with `allowPodExecution` |

What they will never grant:

- **Any verb on `secrets`.** Not `get`, not `list`, not `watch`.
- **A `*` in `resources` or `apiGroups`.** A wildcard reaches Secrets without
  naming them.
- **`escalate` or `bind` on RBAC.** A role that can widen itself makes every
  line above advisory.
- **Any write on RBAC or CRDs.** Reading a Role is how an agent explains a
  `Forbidden`. Writing one is how it grants itself one.
- **Cluster-scoped RBAC reads.** `clusterroles` is a map of every identity in
  the install and which one is worth attacking.

**Verify it rather than trusting this page:**

```sh
kubectl auth can-i get secrets --as=system:serviceaccount:agent-ops:agentops-runtime
```

```powershell
kubectl auth can-i get secrets --as=system:serviceaccount:agent-ops:agentops-runtime
```

It must answer `no`. For a subresource use `--subresource=`, never the slash
form — `kubectl auth can-i` misparses `pods/eviction`.

### Extending the MCP server's read grant

`kubernetes.mcpServers.rbac.extraReadRules` adds read-only rules to the
`agentops-mcp-k8s` ClusterRole, additive to `runtimeReadRules` above.
Default `[]` — a release setting nothing renders exactly today's role.

Reach for it when the fixed read list above doesn't cover a resource the
MCP server needs to read — a third-party CRD is the common case. See
[the Kubernetes integration page](/agent-ops-operator/integrations/kubernetes/)
for a worked example.

Each entry is `{apiGroups, resources, verbs}`, rendered under both
`mcpServers.rbac.mode: readonly` and `full` — the same ClusterRole, so an
extension granted under one mode is the same rule set under the other.

```yaml
kubernetes:
  mcpServers:
    rbac:
      extraReadRules:
        - apiGroups: ["operator.victoriametrics.com"]
          resources: ["vmrules"]
          verbs: ["get", "list", "watch"]
```

The render `fail`s an entry matching any of these shapes, naming the entry:

| Rejected shape | Mirrors |
|---|---|
| a verb outside `get`/`list`/`watch` | this extension is read-only, not a second write path |
| `apiGroups: [""]` with `resources` containing `secrets` | no verb on Secrets, anywhere in this release |
| `apiGroups` or `resources` containing `"*"` | no wildcard in resources or apiGroups |
| `apiGroups: ["rbac.authorization.k8s.io"]` | no RBAC read, which is how a role maps every identity in the install |
| `apiGroups: ["agentops.dev"]` | Conversations, Pipelines and profiles are unreadable from every grant |

Helm cannot check whether the resource is actually installed in the target
cluster. A rule naming a CRD that isn't there renders a ClusterRole granting
nothing reachable, same as any other RBAC rule naming a CRD that hasn't
landed yet.

### Adding a grant the acting role omits

**Do not widen the shipped role.** Add your own, and attach it to the route that
needs it.

1. **Write your own `ClusterRole`** with the rules you need.
2. **Render an account for it** under `rbac.runtime.serviceAccounts`, with your
   role in `bindClusterRoles`.
3. **Name that account on the Pipeline** that needs it.

The grant is then deliberate, separately reviewable, and attached to one route
instead of every agent in the install.

**The role will be wrong at first, and it fails closed.** An agent is refused an
action and says so. Add verbs on evidence, one at a time.

### The runtime

**TWO BLOCKS, AND THE RULE SEPARATING THEM:**

| Block | Holds |
|---|---|
| `global.agentops.runtimeDefaults` | what EVERY runtime inherits |
| `runtimes:` | the runtimes that EXIST, each stating only what DIFFERS |

```yaml
global:
  agentops:
    runtimeDefaults:
      # the agent backend — swap it to change vendor
      image: ghcr.io/kostiantyn-matsebora/agentops-runtime-claude:0.15.0
      credentialsSecret:
        # read by the kubelet, never by the operator
        name: agentops-claude
        # supply `token` and the chart CREATES the Secret
        token: ""
      # set it when the runtime image is not multi-arch
      nodeSelector: {}
      # clones every resolved repository before the agent starts — RELEASE-WIDE,
      # like the image above, since it implements a contract rather than a
      # per-runtime choice
      workspaceSync:
        image: ghcr.io/kostiantyn-matsebora/agentops-workspace-sync:0.1.0

runtimes: []      # the `claude` bundle ships `claude`; `default` is its copy

image:
  # the manager itself; its tag moves per release
  repository: ghcr.io/kostiantyn-matsebora/agentops-manager
```

**The defaults are SUFFICIENT.** The model credential is the only value with no
defensible default, and therefore the only thing you must supply.

**`workspaceSync.image` is release-wide, like the backend image above.** It
clones every conversation's resolved repositories into `/workspace` before
the agent container starts, and is the only place a git credential is read
into a pod.

Empty disables the init container outright, the same guard
`contextSync`/`egressMediation` follow for a chart upgraded ahead of the
manager.

**Another vendor, or the same vendor run a different way, is a bundle, or an
entry stating only its difference.** The chart ships
[Claude CLI](https://kostiantyn-matsebora.github.io/agent-ops-operator/runtimes/claude-cli/),
[Ollama](https://kostiantyn-matsebora.github.io/agent-ops-operator/runtimes/ollama/),
[GitHub Copilot](https://kostiantyn-matsebora.github.io/agent-ops-operator/runtimes/copilot/) and
[pi](https://kostiantyn-matsebora.github.io/agent-ops-operator/runtimes/pi/) as bundles:

```yaml
claude-cli:
  enabled: true
  credentialsSecret:
    token: placeholder-token                  # the same token the claude bundle takes

ollama:
  enabled: true
  endpoint: http://ollama.ollama.svc:11434   # a server you already run
  model: qwen2.5:14b                         # optional while the server has one model

copilot:
  enabled: true
  credentialsSecret:
    token: placeholder-token                  # a GitHub token with Copilot access

pi:
  enabled: true
  provider: anthropic                         # any provider pi's SDK supports
  model: claude-sonnet-5
  credentialsSecret:
    token: placeholder-token                  # the chosen provider's own API key
  piCode: true                                # default: read the checkout's .claude/ like Claude Code, false turns it off

pipelines:
  - name: house-ops
    runtimeRef: claude-cli        # spawns the CLI per unit instead of the default's held-open session
  - name: k8s-observe
    runtimeRef: ollama
  - name: on-call
    runtimeRef: copilot
  - name: release-notes
    runtimeRef: pi
```

A vendor with no bundle is a `runtimes:` entry with its own image, and
whatever differs from the defaults.

**`default` is what a route naming no `runtimeRef` resolves to, and the chart
renders it as a copy of one runtime you declared.** Every runtime keeps its
own name.

Which one is copied is `default: true` on that runtime — on a bundle or a
`runtimes:` entry — or, with none flagged, the first configured.

Every runtime is optional. The `pi` bundle is on by default and flagged
`default: true`, so it is the default on a fresh install, with `claude` beside it.

`pi.default=false` hands the default back to the first configured runtime.
Turning a bundle off moves the default with no rename.

**No runtime at all FAILS the render** when a
route still needs one, naming the routes — rather than leaving conversations in
`Pending` forever with the reason in the manager's log. So do two flags.

**Why the defaults live under `global.`** — a forcing, not tidiness. A subchart
reads no parent scope but that one, and a bundle-shipped runtime has nowhere
else to inherit from. `allowPodExecution` is read from there by a parent helper
the Kubernetes bundle CALLS, where only `.Values.global` resolves.

A wrong credential fails late and quietly. The pod is created, then sits in
`CreateContainerConfigError` while conversations queue behind it.

### Wiring posture: pipelines or coordinator

| Key | Default | Consequence |
|---|---|---|
| `global.agentops.wiringMode` | `null`, which resolves to `pipelines` — or `coordinator` when `global.demo.enabled` is `true` | whether an enabled bundle renders an inline `Pipeline` per route (`pipelines`) or a standalone `AgentCapability` gathered under one chart-rendered `Coordinator` (`coordinator`) |
| `global.demo.wiringShowcase` | `null`, which resolves to `true` only under `demo.enabled: true` with a resolved `wiringMode` of `coordinator` | whether the kubernetes bundle also renders a plain, always-in-thread `Pipeline` (`k8s-observe-pipeline`) beside the chart-rendered `Coordinator`, reusing the observing route's profile and toolset. Explicit `true`/`false` wins both ways. No effect outside demo mode |
| `reaper.enabled` | `false` | under `coordinator` mode, an hourly self-heal survey conversation over every open root. Real LLM cost, so it is opt-in |
| `coordinator.limits` | `maxAgents: 10`, `maxTurns: 10`, `maxMemberTurns: 10`, `maxParallelMembers: 5`, `deadline: 2h` | the ceiling on the chart-rendered `Coordinator`'s own conversation tree. Past `maxAgents`, `maxTurns` or `deadline` the manager closes the conversation `budget-exceeded` and escalates a digest. `maxMemberTurns` fails one member's run and `maxParallelMembers` refuses an `invoke`, and neither closes anything. Each key overrides alone. `0`, or `""` for `deadline`, switches that one limit off. An unset limit in the CRD means unlimited |
| `coordinator.agents` | `[]` | empty renders the contributions-derived roster exactly as before. Set, it REPLACES that roster outright — never merged — with the stated list. Each entry carries `name`, `description`, and either `capability` (-> `capabilityRef`) or `coordinator` (-> `coordinatorRef`), the way to express a nested `Coordinator` member. Each also takes `workspace` (`own`, the default, or `shared`) and `repoContext` (`load`, the default, or `omit`) |
| `coordinator.repositories` | `[]` | the chart-rendered `Coordinator`'s own multi-repository checkout — the same `RepositoryEntry` shape (`name`, `url`, `ref`, `keepGit`, `auth`) a `Pipeline`'s inline capability carries. A non-empty list REPLACES any profile list, never merges |
| `coordinator.workingDir` | `""` | names a `coordinator.repositories` entry this root's own conversation starts in, instead of `/workspace` itself. Valid only with two or more entries. One repository is cloned into `/workspace`, more into `/workspace/<name>` |
| `coordinator.persistence.workspace` | `claimName: ""`, `volumeName: ""`, `size: ""` | the workspace claim this root needs to be a shareable owner — an `emptyDir` workspace cannot be shared. `claimName` names a claim that already exists. `volumeName` makes the chart render a `ReadWriteMany` claim on that volume (`size`, default `10Gi`), mutually exclusive with `claimName`. Unset takes the release default, `persistence.workspace` |
| `coordinator.toolsets` / `coordinator.mcpConfigs` | `[]` / `[]` | extra `MCPToolset` / `MCPConfig` names, ADDITIVE beyond `global.builtinToolsets.coordinate` and the `coordination` server — a shell allows local commits. Pushing needs an MCP server holding its own credential, since the clone credential never reaches an agent |

- **`coordinator.repositories`/`.workingDir`/`.persistence.workspace`/`.toolsets`/`.mcpConfigs`
  make a root a workspace OWNER.** An `agents[]` entry declaring
  `workspace: shared` then mounts this checkout instead of resolving one of
  its own — see [Coordinate agents, "Own a multi-repository
  workspace"](https://kostiantyn-matsebora.github.io/agent-ops-operator/guides/coordinate-agents/#own-a-multi-repository-workspace).
- **Chart rendering only.** It adds no CRD validation or CEL rule making a
  `Pipeline` and a `Coordinator` mutually exclusive, on one object, one
  release or one cluster.
- **Any other value fails the render**, naming the value and the two it
  accepts.
- **`coordinator` mode also renders `agentops-mcp-aops`**, whatever
  `coordination.enabled` says, since the chart-rendered Coordinator binds
  that MCP server by construction — the self-heal reaper does too, when
  `reaper.enabled` turns it on.
- **Reversible.** Set it back, or clear it, and `helm upgrade` — the
  chart-rendered `Coordinator` and its bundles' `AgentCapability` objects
  stop rendering.
- See [Coordinate agents](https://kostiantyn-matsebora.github.io/agent-ops-operator/guides/coordinate-agents/)
  for what each mode deploys and what to watch for when trying `coordinator`
  mode.

### A bundle route's icon

Every chart-rendered authored object (every kind that declares `spec.icon`)
carries an `icon:` value beside its `name:` — `kubernetes.pipelines.observe.icon`
is one. Purely cosmetic: it changes nothing a reconciler decides, only what
the console and the site draw. See
[concepts](https://kostiantyn-matsebora.github.io/agent-ops-operator/concepts/#icons)
for the full reference and the kind-default table.

### Icons

A chart-rendered object's `icon:` is always a built-in `aops:` name, so it
never triggers a fetch. An adopter-authored object may instead name a
public icon set (`mdi:kubernetes`) or an `https://…` URL — the MANAGER
fetches that one, once per distinct reference, and stores the result.

| Key | Default | Bounds |
|---|---|---|
| `global.agentops.iconFetch.enabled` | `true` | whether the manager fetches a non-`aops:` reference at all. `false` leaves every such object on its kind default |
| `global.agentops.iconFetch.serviceTemplate` | `https://api.iconify.design/{prefix}/{name}.svg` | the host a `<set>:<name>` reference resolves against. An `https://…` reference ignores this and names its own host |
| `global.agentops.iconFetch.sizeCapBytes` | `262144` (256 KiB) | enforced while reading the response, not after |
| `global.agentops.iconFetch.timeoutSeconds` | `5` | per attempt, redirects included |

See
[security](https://kostiantyn-matsebora.github.io/agent-ops-operator/security/#threat-model)
crossing 8 for the SSRF floor and the sanitization this fetch always
applies, whatever these values are set to.

### Who may reach what

Nothing restricts which pods may reach this release's components. Several of
them authenticate nobody — the threat, and this control's honest limit, are on
[Security](https://kostiantyn-matsebora.github.io/agent-ops-operator/security/#network-segmentation).

- The **MCP servers** accept any caller. Under `kubernetes.allowMutations: true`
  the Kubernetes one holds an acting role — an agent reaches the cluster through
  it, so it is the same wall.
- The **manager's work contract** takes no credential.
- The **console's API** answers below its authenticating proxy. The frontend
  is the console's one entry. The backend believes the identity headers it is
  sent, so it must be reachable from the frontend alone.

Two switches, and they close different things. One is on by default.

| Key | Default | What it bounds |
|---|---|---|
| `global.agentops.networkPolicy.enabled` | `false` | **who may connect** — one policy per component, allowing only the callers your wiring implies. The console gets two: the frontend admits the release namespace and `consoleFrom`, and the backend admits the frontend alone |
| `global.agentops.runtimeDefaults.egressMediation.enabled` | **`true`** | **what a connected agent may do** — the bound toolsets, enforced outside the agent |

**Network policy applies successfully on a cluster that does not enforce it, and
protects nothing.** There is no error. This chart cannot detect the difference,
so the install output tells you how to check rather than calling your components
protected.

Two things to name when you enable it, or they break quietly:

```yaml
global:
  agentops:
    networkPolicy:
      enabled: true
      # a collector outside this namespace, or metrics go silent
      metricsFrom:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: monitoring
      # your ingress controller, or the console frontend becomes unreachable
      consoleFrom:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: ingress-nginx
```

### Enforcing the toolset

A route's toolsets reach the agent in the runtime pod, as `--allowedTools` on
`runtime-claude-cli` and `runtime-ollama`, and as a per-invocation callback on
`runtime-claude` and `runtime-copilot`. Either shape configures a
**cooperating** agent. What that leaves open is on
[Security](https://kostiantyn-matsebora.github.io/agent-ops-operator/security/#egress-control).

An agent that can run commands reaches a bound MCP server directly and calls
whatever that server registers. Routes you declare in `pipelines:` can bind
`agentops-shell`, and the `kubernetes` acting route gets it when
`allowPodExecution` is on, so this is the common case, not an exotic one.

`global.agentops.runtimeDefaults.egressMediation.enabled` puts a proxy in the
runtime pod that the agent's traffic cannot route around, and enforces the bound
toolsets there.

**IT IS ON BY DEFAULT.** The wall that constrains an agent that does not
cooperate should not be something you have to discover.

Know two things about the cost.

1. It adds a **privileged init container** (`NET_ADMIN`) that installs the
   redirect and exits before the agent starts. **A namespace under `restricted`
   Pod Security admission REFUSES it** — at POD ADMISSION, when a conversation
   starts, not at render. Turn it off before installing there:

   ```yaml
   global:
     agentops:
       runtimeDefaults:
         egressMediation:
           enabled: false
   ```

2. It adds a container per active conversation.

**A single runtime can decline it** instead, with `egressMediation.enabled:
false` on its `runtimes:` entry or on the `claude:` bundle — a vendor reaching
no MCP server has nothing to mediate.

Two things it does not cover, by design:

- **stdio MCP servers**, which are child processes of the agent container.
- **`https` MCP endpoints**, which would need TLS interception inside the pod
  running the model's output.

Neither is passed off as enforced. The conversation's `EgressMediated` condition
names what is not covered.

### State store

This key sets where the manager keeps conversation state, `Signal`s, and each
source's cooldown window (the ingest cooldown) and receipt counters.

| Key | Default | Consequence |
|---|---|---|
| `stateStore.backend` | `nats` | the one backend the manager uses. `nats` keeps state on its own clustered volumes. `kube` keeps it in the custom resources instead |

**`nats` becoming the default is BREAKING.** A fresh install runs three more
pods and three more volumes for it. `kubectl get conv` / `kubectl get sig`
no longer show anything live — the console does, on either backend.

See [the changelog](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/docs/CHANGELOG.md)
for the version this shipped in. Pin the old behaviour:

```yaml
stateStore:
  backend: kube
```

`kube` keeps the `Conversation`, `ConversationInput` and `Signal` custom
resources, the window in `SignalSource.status.cooldown` and the receipt
counters beside it in `SignalSource.status`. They are byte-identical under
it, so `kubectl get conv` and `kubectl get sig` work exactly as before this
backend existed.

**Exactly one backend is selected.** The render refuses anything else:

- an unknown `backend`
- a selected backend whose bundle is off
- two backend bundles on at once

The default enables the `nats` bundle with no second value touched. Pinning
`kube` needs only the one value above and renders no bundle. The manager
reads the choice as `STATE_BACKEND`, and a value its binary does not carry
stops it at start, naming the value.

**An upgrade from `kube` imports automatically.** The first start on `nats`
copies every conversation, run, queued input, signal, cooldown window,
receipt counter and adapter state out of the custom resources before the manager reports ready.

It leaves the custom resources in place. See
[the changelog](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/docs/CHANGELOG.md)
for the rollback caveat before you upgrade a production install.

#### The `nats` bundle

The clustered JetStream server the default backend runs on three replicas
of, from `chart/charts/nats/values.yaml`:

{: .ao-callout}
> **A production install runs at least three NATS pods.** The chart refuses
> `nats.replicas` below `3` outside demo mode, and refuses `nats.storageReplicas`
> above `nats.replicas`. More than three pods is fine, and each stream still
> keeps `nats.storageReplicas` copies. Only demo mode runs one pod.

| Key | Default | Consequence |
|---|---|---|
| `nats.replicas` | `3`, or `1` under demo mode | NATS server pods. Outside demo mode it cannot be less than `3`, and may be more. Scaling the pods never changes how many copies each stream keeps |
| `nats.storageReplicas` | `3`, or `1` under demo mode | how many servers keep a copy of each stream, for the state store and for the command processor on the same servers. It cannot exceed `nats.replicas`. The manager passes it through and has no default of its own. Streams that exist are brought to the new value on the manager's next start |
| `nats.persistence.size` | `10Gi` | each server's own store directory |
| `nats.persistence.storageClassName` | `""` | the cluster's default provisioner — same convention as `persistence.context` above |
| `nats.auth.user` | `""` | an explicit username. Left empty, it is the literal `nats`, never generated |
| `nats.auth.password` | `""` | an explicit password. Left empty, the chart generates one |
| `nats.auth.existingSecret` | `""` | a Secret you already made, read before the chart generates anything. It must carry the keys `user` and `password` |
| `nats.podDisruptionBudget.maxUnavailable` | `1` | servers the budget allows down at once. Losing a second loses quorum, not data |

The password resolves in the same order as `adapterAuth`/`controlPlaneAuth`:
an explicit value, then the existing Secret, then generation on install
only. The username is never generated.

An upgrade that finds no Secret fails the render, naming
`agentops-nats-credentials` and `nats.auth.existingSecret`. The manager receives `NATS_URL`, `NATS_USER` and `NATS_PASSWORD` by
`valueFrom`, so it reads no Secret of its own.

Every value here, and the rest the dependency takes, is in
[`chart/charts/nats/values.yaml`](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/chart/charts/nats/values.yaml)
— this section names only what you are likely to set.

### Command processor

Where the manager accepts work durably and runs it later, on any replica —
independent of the state store above. The `commandBus.*` keys keep their names:
a chart key is a published interface, not prose.

| Key | Default | Consequence |
|---|---|---|
| `commandBus.backend` | `nats` | `nats` keeps the messages and task records on a clustered server. `memory` keeps them in one process's heap and loses every waiting conversation input on a restart — tests and local development only, refused above one `replicas` |
| `commandBus.consumerConcurrency` | `4` | consumers per queue, per replica |
| `commandBus.handlerTimeout` | `5m` | the longest one message may be processed. At the deadline the handler is cancelled and the attempt fails, to be delivered again up to its attempts, then parked. Renders `COMMANDBUS_HANDLER_TIMEOUT` |
| `commandBus.channelReceiptAdapters` | `[console]` | the channel adapters whose acknowledgement is only their receipt of an op: no delivery TTL, no report, and the manager deletes the op at the acknowledgement. Renders `CHANNEL_RECEIPT_ADAPTERS`. An empty list means none, so every adapter must report |
| `commandBus.deliveryTtl.stable` | `10m` | how long an adapter has, from acknowledging a reply or an input card, to report it done. With no report the manager fails it, final. Renders `CHANNEL_DELIVERY_TTL_STABLE` |
| `commandBus.deliveryTtl.ephemeral` | `2m` | the same for an ack or a notice. `CHANNEL_DELIVERY_TTL_EPHEMERAL` |
| `commandBus.deliveryTtl.topic` | `5m` | the same for `ensure-topic` and `close-topic`. `CHANNEL_DELIVERY_TTL_TOPIC` |
| `commandBus.deliveryTtl.deleteConversation` | `5m` | the same for `delete-conversation`. `CHANNEL_DELIVERY_TTL_DELETE_CONVERSATION` |

**Raise a delivery TTL only if a surface is slow.** An adapter spends its TTL retrying against the surface, so a longer one lets a rate-limited surface be ridden out for longer.

It also holds a conversation's later messages longer behind a message the adapter lost.

**Conversation inputs ride this bus.** The `in.conversation` queue holds every input a conversation has not yet run.

- **Install a durable bus on every `kube` installation.** Inputs no longer live on the conversation record, so the `memory` backend is unsafe on `kube` even at one replica: a restart loses every waiting input, which cannot be derived again.
- **The `in.conversation` queue is never dropped.** It has no expiry and no dead-letter drop.
- **It is compiled in, not configured.** The ack wait is 65 minutes and the dedup window 24 hours, so a run can outlast any other queue's lease.

**Other per-queue tuning has no value here.** Attempts, backoff, TTL, the dedup
window and the park cool-off are compiled-in starting values, one set per
queue, with no chart or environment override yet.

#### The command processor's NATS

**By default, with the state store on `nats`, the command processor uses its NATS server and credential, and you set nothing.** Its buckets are separate from the state store's, on the same server.

With the `kube` state store there is no server to share, so the default renders the dedicated bundle.

The keys below only matter if you opt into a dedicated server (`commandBus.nats.enabled: true`) or an external one (`commandBus.nats.url`).

The dedicated bundle comes from `chart/charts/commandbus/values.yaml` — not a second copy of the state store's `nats` bundle above, since every object in that bundle is named by a literal no second instance could share.

| Key | Default | Consequence |
|---|---|---|
| `commandBus.nats.enabled` | `null` | unset shares the state store's NATS. `true` renders a dedicated bundle |
| `commandBus.nats.url` | `""` | an external server instead of the shared or dedicated one. Mutually exclusive with a dedicated bundle |
| `commandBus.nats.replicas` | `3` | servers in the dedicated command processor bundle, and the copies each of its streams keeps. On the shared state servers the command processor follows `nats.storageReplicas` instead. Behind an external `commandBus.nats.url` the manager sends no count |
| `commandBus.nats.persistence.size` | `10Gi` | each server's own store directory |
| `commandBus.nats.persistence.storageClassName` | `""` | the cluster's default provisioner |
| `commandBus.nats.auth.user` | `""` | an explicit username |
| `commandBus.nats.auth.password` | `""` | an explicit password. Left empty, the chart generates one |
| `commandBus.nats.auth.existingSecret` | `""` | a Secret you already made, read before the chart generates anything |
| `commandBus.nats.podDisruptionBudget.maxUnavailable` | `1` | servers the budget allows down at once |

The credential resolves in the same order as the state store's own: an
explicit value, then an existing Secret, then generation on install only.

**The render refuses a contradiction, naming the value:**

- `commandBus.backend` outside `{memory, nats}`.
- Both a dedicated bundle and `commandBus.nats.url` set, or `enabled: false` with no URL.
- `commandBus.nats.url` set with no credential.
- `commandBus.backend: memory` with `replicas` above `1`.

A URL needs its own credential the same way the bundle does —
`commandBus.nats.auth.user`/`.password`, or `.existingSecret`.

Every value here, and the rest the dependency takes, is in
[`chart/charts/commandbus/values.yaml`](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/chart/charts/commandbus/values.yaml).

### Capacity

| Key | Default | Consequence |
|---|---|---|
| `maxActiveConversations` | `5` | how many ordinary conversations hold a pod at once — a conversation with no `spec.causedBy`. Over-cap work waits in `Pending` with no pod and no thread |
| `maxActiveMembers` | `5` | the same cap for Coordinator members, a separate pool — a conversation an `invoke` created, `spec.causedBy` set. A full pool never blocks the other, and total pods can reach the sum of both |
| `maxQueuedConversations` | `50` | the backlog bound, both pools together. `0` queues nothing. Past it, a chat message is declined and the sender is told. A machine signal stays `Pending` and routes when the backlog drains |
| `global.agentops.runtimeDefaults.idleTtlMinutes` | `1` | how long a finished agent keeps its pod. Raise it for expensive startup |
| `replicas` | `2`, or `1` under demo mode | how many manager pods run. Demo mode is one node, where a second pod would sit Pending behind its own anti-affinity, so it defaults to one and drops that rule. A value you type wins in both modes. Safe above 1: every channel op is bus-backed and visible to every replica, never served from an in-memory queue only the leader populated |
| `signalConsumerConcurrency` | `4` | how many consumers route stored signals at once on the leader. Messages of one `(source, initiationId)` still run one at a time, in arrival order |
| `signalRetryDeadline` | `1h` | how long a claimant may sit `Routing` before the leader marks it `Failed`, measured from the signal's first attempt |
| `maxSignalsPerSource` | `200` | the cap on non-terminal `Signal`s per source. Over it the leader evicts the oldest |
| `signalTtlRouted` | `8h` | how long a `Routed` signal is kept, from `status.completedAt` |
| `signalTtlDropped` | `4h` | the same for `Dropped` |
| `signalTtlFailed` | `72h` | the same for `Failed` |
| `claimStalenessSeconds` | `90` | **retired, kept rendering, no longer read.** Used to bound a reconciler-held dispatch claim the command processor's own dedup now makes unnecessary |

### The agent's power

What this bounds, and what it does not, is on
[Security](https://kostiantyn-matsebora.github.io/agent-ops-operator/security/#cluster-authorization).

| Key | What it does |
|---|---|
| `rbac.runtime.serviceAccounts` | the identities this install DECLARES, each with its own posture, for a Pipeline to NAME. Default `[]` — the only source of runtime permissions |
| `global.agentops.runtimeDefaults.serviceAccountName` | the identity every route INHERITS. A REFERENCE this chart does not create. Default `agentops-runtime`, the floor |
| `global.agentops.runtimeDefaults.allowPodExecution` | may it create or enter a pod. Default `false` — and the kubernetes bundle's agent is told so, see above |

Each `serviceAccounts` entry takes:

| Field | Default | Is |
|---|---|---|
| `name` | — | what a Pipeline's `serviceAccountName` refers to |
| `create` | `true` | `false` references an account you own |
| `clusterRoles` | `[]` | rules to create and bind |
| `bindClusterRoles` | `[]` | existing ClusterRoles to bind |
| `namespaced` | `[]` | Roles in other namespaces |

**An entry stating none of the three is created holding nothing** — a named
identity for an audit, with no grant.

Start from `agentops.runtimeReadRules` and `runtimeWriteRules` in
`chart/templates/_helpers.tpl` and copy what you want. Read what you copy: where
the helper emits the write rules they are gated by `allowPodExecution`, and a
hand-written copy is not.

### Access

| Key | Default | Consequence |
|---|---|---|
| `adapterAuth.secretName` | `agentops-adapter-token` | the token every adapter authenticates with. Change it and every adapter 401s until restarted |
| `controlPlaneAuth.secretName` | `agentops-control-plane-token` | the token guarding `/control-plane/*` (`docs/contracts.md`). Generated the same way as `adapterAuth`, into its own Secret. Unset, the surface refuses every request with 503 |
| `stateReadAuth.secretName` | `agentops-state-read-token` | the token guarding `/state/*` for a caller that is not an adapter — today, housekeeping and the console. Generated the same way, into its own Secret, and refused at render if it equals `adapterAuth.token` or `controlPlaneAuth.token` |
| `console.enabled` | `true` | the browser console, on by default. It renders two workloads, the backend and the frontend |
| `console.backend.image.repository` / `.tag` | the release image | the console backend, image `agentops-console-backend`. `--reuse-values` from a release before the split carries no such key, so pass both image keys explicitly. The render refuses an empty image rather than deploying one |
| `console.frontend.image.repository` / `.tag` | the release image | the console frontend, image `agentops-console-frontend` |
| `console.backend.port` | `8080` | the port the backend listens on, which its `ChannelAdapter` names in `spec.port` |
| `console.frontend.replicas` | `1` | the frontend is stateless and scales. The backend is a singleton |
| `console.frontend.resources` | `{}` | the frontend's resources. `console.resources` applies to the backend |
| `console.image` | retired | **ignored**. The console was one image, `agentops-console`, and is two now. `NOTES.txt` names the keys that replace it. Remove it, and set the two new keys if it was a pin |
| `console.defaultLook` | `workspace` | the look a viewer who chose none gets. `workspace` is the one look. `classic` was removed and is tolerated with a `NOTES.txt` warning, then falls back to `workspace`. Any other value fails the render. A viewer's own choice always wins |
| `console.defaultTheme` | `default` | the theme a viewer who chose none gets. An id the console does not ship fails the render and names the known ones. A viewer's own choice always wins |
| `console.write.enabled` | `true` | gates both write paths, the chat composer and "new conversation". `false` makes the console a strict viewer: the affordances disappear and the endpoints refuse |
| `console.signalSourceName` | `""` (the console's `name`) | the SignalSource the console originates conversations from. Declare several when you want the composer to offer separate starting points |
| `console.metrics.url` | `""` | optional Prometheus or VictoriaMetrics query endpoint. With it the console draws long windows as labelled aggregates. Without it they read as unavailable |
| `console.modules.<id>.enabled` | `true` | one switch per module: `overview`, `queues`, `config`, `topology`, `conversations`. Only an explicit `false` disables one. An unknown id fails the render and names the known ones |

The console's own values — its token, ingress, TLS and forward-auth — are in
[console.md](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/docs/console.md),
which owns the trust boundary.

### Housekeeping

| Key | Default | Consequence |
|---|---|---|
| `retention.autoclose.enabled` | `false` | close idle finished conversations. Reversible — a closed conversation reopens |
| `retention.autoclose.idleAge` | `168h` | idle time, never lifetime |
| `retention.autodelete.enabled` | `false` | **irreversible.** `status.runs[].result` is the only durable copy of an answer |
| `retention.autodelete.closedAge` | `720h` | how long you want to be able to read it, not how long until it is tidy |
| `housekeeping.enabled` | `false` | the CronJob that reclaims disk for conversations that no longer exist |

### Lifecycle

**The CRDs are not values.** They live in the chart's `crds/` directory, which
Helm applies before anything else — that is what lets one release install the
CRDs *and* the Pipelines and Channels that are instances of them.

| Was | Now |
|---|---|
| `crds.enabled: false` | `helm install --skip-crds` |
| `crds.keep: true` | inherent — Helm never deletes CRDs it installed from `crds/` |

**Helm never upgrades them either.** When a release changes a CRD field, its
entry in [CHANGELOG.md](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/docs/CHANGELOG.md) says so and gives you the `kubectl apply`
line. Nothing else in the chart needs that treatment.

## Telegram router

Set under the `telegram` bundle. `router.callPort` is reversible with a
`helm upgrade`. `gatewayUrl`/`gatewayToken` are not values you set — they
are keys of the chart-generated Secret `agentops-telegram-gateway`,
listed here for completeness.

| Key | Default | Consequence |
|---|---|---|
| `router.callPort` | `8080` | the port the router's Service and NetworkPolicy serve `POST /telegram/call/{method}` on |
| `gatewayUrl` | rendered | the router URL, re-rendered from `router.callPort` on every upgrade `lookup` can see the Secret |
| `gatewayToken` | generated once | the call token, generated at install and left untouched by every later upgrade. A hand-built Secret must carry both keys |
