# console-network-identity Specification

## Purpose

The console's two workloads, the traffic each edge may carry and the identity each workload holds. Every process holds only what its job needs, and every edge between processes is admitted by a policy that is tested against the pods it must select.

## Requirements

### Requirement: The console is two workloads, each with its own identity

The console SHALL run as two workloads. Each SHALL hold the Kubernetes identity and the manager identities in this table and nothing more.

| Workload | Owned by | Kubernetes identity | Manager identities |
|---|---|---|---|
| Frontend | the chart | none, no token mounted | none |
| Console backend | the console's `ChannelAdapter`, which also serves the console's `SignalAdapter` | a read-only account | channel (ops, acknowledgement, state read), signal, command |

No workload SHALL hold an identity that the other workload's job needs.

#### Scenario: Each identity has one holder

- **WHEN** the two workloads are inspected
- **THEN** the channel, signal, state-read and command identities are held only by the console backend, and the frontend holds none

#### Scenario: The frontend holds no credential

- **WHEN** the frontend's environment and mounts are inspected
- **THEN** they contain no token, no Secret and no manager credential

### Requirement: The frontend mounts no ServiceAccount token

The frontend pod SHALL run as the release's floor account with no ServiceAccount token mounted. The account SHALL be bound to nothing.

#### Scenario: No token is mounted

- **WHEN** the frontend pod is inspected
- **THEN** it has no mounted ServiceAccount token

### Requirement: The console backend holds a read-only Role and no more

The chart SHALL grant the console backend's account a Role that holds `get`, `list` and `watch` on the `agentops.dev` configuration kinds, `deployments`, `pods` and `cronjobs`, and the same on `pods` in the conversations namespace of a split release.

It SHALL hold no write verb on any resource and no access to `secrets`.

It SHALL hold no grant on `conversations`, `conversationinputs` or `signals`. It SHALL read those through the manager's state surface.

#### Scenario: The console backend account cannot write

- **WHEN** access is checked for the console backend's account on every resource it reads
- **THEN** `create`, `update`, `patch`, `delete` and `deletecollection` are denied on each

#### Scenario: The console backend account cannot read a Secret

- **WHEN** access to `secrets` is checked for the console backend's account
- **THEN** every verb is denied

### Requirement: The console backend admits ingress only from the frontend

A NetworkPolicy SHALL admit ingress to the console backend only from the frontend pods. Every other source SHALL be refused, including every other pod of the release namespace.

The console backend SHALL trust the identity headers on a request only because the policy admits that request from the frontend alone.

#### Scenario: A stray pod cannot reach the console backend

- **WHEN** a pod that is not the frontend dials the console backend's Service or pod address
- **THEN** the connection does not complete

### Requirement: The frontend keeps today's admission

A NetworkPolicy SHALL admit ingress to the frontend's page port from the pods of the release namespace and from the peers named by `global.agentops.networkPolicy.consoleFrom`, as the console's policy does today. This change SHALL NOT narrow it. The page port is the frontend server's 8080, whatever `console.port` sets on the Service.

#### Scenario: A pod of the release namespace is admitted

- **WHEN** a pod in the release namespace dials the frontend
- **THEN** the request reaches the frontend

#### Scenario: A listed peer is admitted

- **WHEN** a pod that `consoleFrom` names dials the frontend
- **THEN** the request reaches the frontend

#### Scenario: An outside pod is refused

- **WHEN** a pod outside the release namespace that `consoleFrom` does not name dials the frontend
- **THEN** the connection does not complete

### Requirement: The frontend's probe port is admitted from the node

The frontend's NetworkPolicy SHALL carry a second ingress rule for the probe port 8081 with no `from`, because the kubelet's probe comes from the node, which no pod or namespace selector can express. The rule SHALL admit that port and no other. The port SHALL serve one fixed answer at `/healthz` and nothing else.

The manager's probe port is admitted the same way.

#### Scenario: The probe is admitted on a policy-enforcing cluster

- **WHEN** the frontend runs in a cluster that enforces its policy, and the kubelet probes `/healthz` on 8081
- **THEN** the probe is answered and the frontend becomes Ready

#### Scenario: The page port stays closed to unadmitted pods

- **WHEN** a pod that no rule admits dials the frontend's page port
- **THEN** the connection does not complete

### Requirement: The manager admits the console backend by its adapter label and does not admit the frontend

The manager's policy SHALL admit the console backend on its API port by the label every channel adapter pod carries. The existing rule for `app.kubernetes.io/name: agentops-adapter` already covers the console backend, so this change SHALL add no manager rule. It SHALL NOT admit the frontend.

#### Scenario: The console backend reaches the manager

- **WHEN** the console backend calls the manager
- **THEN** the call is admitted

#### Scenario: The frontend does not reach the manager

- **WHEN** the frontend dials the manager's API port
- **THEN** the connection does not complete

### Requirement: Policies restrict ingress only

The console's policies SHALL restrict ingress and SHALL NOT restrict egress. An egress allow-list is outside this capability.

#### Scenario: Only ingress is restricted

- **WHEN** the rendered console policies are inspected
- **THEN** each lists ingress as its only policy type

### Requirement: Workload labels are defined once and a test proves the policies select the pods

The chart SHALL define the frontend's selector labels in one helper, and the frontend's Deployment, Service and policies SHALL take them from it.

The console backend's pod carries the labels the reconciler sets, `agentops.dev/adapter: <name>` among them. Every policy that selects the console backend SHALL use only labels the reconciler's contract names, built from the console's adapter name and never from the channel's name.

A render test SHALL prove that each policy selects exactly the pods of the workload it names and no other. A system test SHALL prove the same against the running pods.

#### Scenario: A wrong label is caught

- **WHEN** a policy selects a label that no workload carries
- **THEN** the render test fails and names the policy

#### Scenario: Two workloads are not selected together

- **WHEN** the console backend's policy is rendered
- **THEN** it selects the console backend pods and not the frontend pods

### Requirement: Every wired flow of the console is allowed

The existing test that every wired flow is allowed SHALL cover each edge of the console.

| From | To | Carries |
|---|---|---|
| Ingress or proxy | frontend | browser traffic with identity headers |
| Kubelet | frontend | the probe, on 8081 |
| Frontend | console backend | `/api` and the live stream, proxied by the frontend to Service `agentops-console-backend` |
| console backend | manager | the ops stream and acknowledgements, state reads, activity stream, signals, commands |
| console backend | Kubernetes API | get, list and watch |

#### Scenario: A removed rule fails the test

- **WHEN** the policy that admits the frontend to the console backend is removed from the chart
- **THEN** the wired-flow test fails and names the frontend to console backend edge

### Requirement: A cluster test proves the isolation

A system test SHALL run in a cluster that enforces policies.

1. From a stray pod in the release namespace, the console backend SHALL be unreachable.
2. From the frontend pod, the manager SHALL be unreachable.
3. Through the frontend, a browser request SHALL reach the console backend, and the live stream SHALL arrive unbuffered.
4. As the console backend's account, every write verb on every resource SHALL be denied.

#### Scenario: The stray pod is refused

- **WHEN** a pod outside the console dials the console backend
- **THEN** the connection does not complete

#### Scenario: The console backend account is read-only in the cluster

- **WHEN** the console backend's account is asked to perform each write verb
- **THEN** the API server denies every one
