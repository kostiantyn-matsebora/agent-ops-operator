# channel-adapter-lifecycle

## Purpose

The ChannelAdapter CRD and its reconciler: declaring a channel-type implementation as a CR whose adapter workload the reconciler owns, with per-adapter derived auth, kubelet-only credential projection from Channels, and served/not-served visibility on both sides.

## Requirements

### Requirement: ChannelAdapter CRD declares an implementation, never credentials
The `ChannelAdapter` CRD SHALL declare a channel-type implementation as pure implementation: required `spec.image` plus workload-run properties (`singleton` defaulting true, `resources`). It SHALL carry **no configuration surface**: there is no `env` field and no credentials — per-surface settings live on the served Channels (`config`, `credentialsSecretRef`). **The CR name IS the routing key**: Channels whose `spec.adapter` equals the adapter's name are served by it; one adapter per implementation holds by construction (Kubernetes name uniqueness), with no conflict machinery.

#### Scenario: Plug a new channel type with CRs only
- **WHEN** a `ChannelAdapter` named `slack` naming an image is applied, followed by a `Channel` with `spec.adapter: slack`
- **THEN** the adapter workload is created and serves the channel without any operator, chart, or helm change

#### Scenario: No configuration on the implementation
- **WHEN** a `ChannelAdapter` manifest carries an `env` or `type` field against the new CRD
- **THEN** the fields are rejected/pruned — configuration belongs on Channels, and the name already identifies what the adapter serves

#### Scenario: Duplicate implementation impossible by construction
- **WHEN** a second `ChannelAdapter` with the same name is applied
- **THEN** the API server rejects it as an ordinary name conflict — no TypeConflict condition exists

### Requirement: Reconciler owns the adapter workload

The ChannelAdapter reconciler SHALL render and own (ownerRef) a Deployment per
adapter. **IT SHALL CREATE NO ServiceAccount.**

It SHALL name the account resolved from `spec.serviceAccountName` — a
REFERENCE, with the same semantics as `SignalAdapter.spec.serviceAccountName`
— falling back to the release's FLOOR account, and SHALL mount that
account's token.

The Deployment SHALL carry:

- `MANAGER_URL`
- **`ADAPTER_NAME`** (the CR's name — one env name across both adapter surfaces, replacing `CHANNEL_TYPE`)
- `POD_NAMESPACE`
- the per-adapter derived token

It SHALL run `replicas 1` with `Recreate` when singleton, and project each
served Channel's `credentialsSecretRef` as `envFrom` under
`AGENTOPS_CRED_<CHANNEL>_` (collisions reported, never silently overwritten).
Channel add/remove/credential changes roll the pod. Deleting the
ChannelAdapter SHALL remove the workload. Channels select the adapter by
`spec.adapter` equalling the CR's name.

The operator SHALL create and bind no RBAC. What the named account may do
remains an external grant against the account the chart rendered — for the
console, the read-only Role the chart binds to `agentops-adapter-<name>`.
That is the channel-adapter workload name. `agentops-channel-<name>` does not
exist.

**EVERY CHANNEL ADAPTER SHARES ONE `app.kubernetes.io/name`, SO IT CANNOT
TELL INSTANCES APART.** `console` and `telegram` both render
`agentops-adapter` today, collapsing both into one node in label-grouping
tooling — a service map, a dashboard, `kubectl get pods -l`.

This holds even for the console, which is itself an ordinary
`ChannelAdapter` CR and gets no special treatment.

The Deployment, its Pod template, and its Service (when rendered) SHALL
additionally carry `app.kubernetes.io/instance: <CR name>`.

`app.kubernetes.io/name` is UNCHANGED. `chart/templates/networkpolicy.yaml`
selects ingress to the manager by that exact value for every channel
adapter, so repurposing it would break that policy. `app.kubernetes.io/instance`
is additive only — no existing Deployment, Service, or NetworkPolicy
selector reads it.

#### Scenario: Singleton discipline enforced
- **WHEN** a singleton ChannelAdapter's Deployment is rendered
- **THEN** it has replicas 1 and Recreate strategy, so no rollout ever runs two instances side by side

#### Scenario: Zero ambient authority
- **WHEN** a ChannelAdapter naming no account starts
- **THEN** it runs as the floor account — every verb denied, and nothing the operator created or bound

#### Scenario: The reconciler creates no ServiceAccount
- **WHEN** any ChannelAdapter is reconciled
- **THEN** no ServiceAccount object is created by the operator, whatever the CR declares

#### Scenario: A channel adapter that reads the API names its account
- **WHEN** the console's ChannelAdapter names the account the chart granted its read-only Role
- **THEN** its pod runs as that account with the token mounted, and the grant and the identity are read from one file

#### Scenario: Contract env carries the adapter's identity
- **WHEN** a ChannelAdapter named `telegram` is reconciled
- **THEN** its pod runs with `ADAPTER_NAME=telegram` and no `CHANNEL_TYPE`

#### Scenario: Distinct instances carry distinct instance labels
- **WHEN** ChannelAdapters named `console` and `telegram` are both reconciled
- **THEN** both Deployments carry `app.kubernetes.io/name: agentops-adapter`, and their Pod templates carry `app.kubernetes.io/instance: console` and `app.kubernetes.io/instance: telegram` respectively

#### Scenario: A rendered Service carries the instance label
- **WHEN** a ChannelAdapter named `telegram` is reconciled and its Service is rendered
- **THEN** the Service carries `app.kubernetes.io/instance: telegram`

### Requirement: Channel credentials are projected into the adapter pod
For every `Channel` of the adapter's type with `credentialsSecretRef`, the reconciler SHALL project the secret into the adapter pod spec as `envFrom` under the deterministic prefix `AGENTOPS_CRED_<CHANNEL>_` (every key `K` becomes env `<prefix>K`), resolved by the kubelet — no component reads secret values or key names through the API. Channel additions, removals, or credential changes SHALL roll the adapter pod. Sanitized-name collisions SHALL be reported as a condition, never silently overwritten.

#### Scenario: Multi-bot through one adapter
- **WHEN** two `adapter: telegram` Channels reference different bot-token Secrets
- **THEN** the single adapter pod carries both projected credentials and can serve both bots

#### Scenario: Credential change rolls the pod
- **WHEN** a Channel's `credentialsSecretRef` is changed to another Secret
- **THEN** the adapter Deployment's pod template changes and the pod restarts with the new projection

### Requirement: Unserved channel types are visible
A `Channel` whose `spec.adapter` has neither an in-process provider nor a Ready `ChannelAdapter` SHALL carry a `Served=False` condition; it SHALL flip to True when an adapter becomes ready. `ChannelAdapter.status` SHALL report deployment state and the adapter's contract-reported readiness.

#### Scenario: Typo'd type is diagnosable
- **WHEN** a Channel is created with `adapter: slak` and nothing serves that type
- **THEN** the Channel shows `Served=False` instead of ops queueing silently forever

### Requirement: ChannelAdapter port yields a reconciler-owned Service
`ChannelAdapter.spec` SHALL support `port` with the same semantics as `SignalAdapter.spec.port`. When set, the reconciler owns a Deployment and a Service named after the adapter's workload — `agentops-adapter-<name>` — targeting the adapter pod on that port, and injects `LISTEN_ADDR` into the pod.

Charts ship no adapter connectivity. Clearing the field SHALL remove the Service. The port-to-Service behavior already holds in the implementation. The Deployment ownership and the console's fixed name are new with this change.

The console is the one named exception. A `ChannelAdapter` carrying the label `app.kubernetes.io/name: agentops-console` is the product's own multi-role container, so its workload and Service are named `agentops-console-backend`, whatever the CR is called.

Everything else about the adapter contract is unchanged: the routes, the derived token, the CR name as routing key and the credential projection.

The pod keeps the generic adapter label `app.kubernetes.io/name: agentops-adapter`, so the manager's existing policy admits it. Only the CR carries `agentops-console` to select the fixed name.

#### Scenario: Port creates the Service
- **WHEN** a ChannelAdapter named `slack` sets `port: 8080`
- **THEN** Service `agentops-adapter-slack` exists targeting the pod's port 8080 and the pod runs with `LISTEN_ADDR` injected

#### Scenario: The console's adapter is named for the console backend
- **WHEN** a ChannelAdapter carrying the label `app.kubernetes.io/name: agentops-console` sets `port: 8080`, whatever its name
- **THEN** Deployment and Service `agentops-console-backend` exist, and `ADAPTER_NAME` and the derived token still follow the CR's name

#### Scenario: Removing the port removes the Service
- **WHEN** `port` is removed from the ChannelAdapter spec
- **THEN** the reconciler deletes the owned Service

### Requirement: A ChannelAdapter declares whether it may read state
The `ChannelAdapter` CRD SHALL carry an optional boolean `spec.stateAccess`, defaulting to false.

When true, the adapter's derived token SHALL open the manager's state read surface. When false or absent, that token SHALL be refused by the read surface, which names the adapter and the field.

The field SHALL grant nothing else. It SHALL NOT change the adapter's Kubernetes identity or its other manager scopes.

#### Scenario: Silence grants nothing
- **WHEN** a ChannelAdapter does not set `stateAccess`
- **THEN** its derived token is refused on the state read surface

#### Scenario: Declaring the reach opens only the read surface
- **WHEN** a ChannelAdapter sets `stateAccess: true`
- **THEN** its derived token is accepted on the state read surface and no other scope of that adapter changes
