## RENAMED Requirements

- FROM: `### Requirement: Console ships as an opt-in chart bundle of CRs`
- TO: `### Requirement: The console ships as a chart bundle of two workloads`

- FROM: `### Requirement: The console runs as its own single-replica component`
- TO: `### Requirement: The console runs as two workloads, each its own failure domain`

## MODIFIED Requirements

### Requirement: The console ships as a chart bundle of two workloads
The console SHALL ship as a chart bundle and SHALL be **enabled by default** (`console.enabled: true`). The bundle SHALL hold the CRs and RBAC of the console backend and the chart-rendered frontend.

- The CRs are a ChannelAdapter, a Channel, an externally-served SignalAdapter, a SignalSource and the UI token Secret.
- The RBAC is a read-only Role and RoleBinding for the console backend.
- The frontend is a Deployment and the Service `agentops-console`, rendered by the chart.
- The ChannelAdapter reconciler owns the console backend's Deployment and, because `spec.port` is set, its Service.

Setting `console.enabled: false` SHALL remove the CRs and the frontend, and with them every console Deployment, pod and Service. Channels naming `adapter: console` SHALL report `Served=False`, conversations SHALL keep their other threads, and no other component SHALL be affected.

The UI token Secret SHALL take its value from a defined source order.

1. An explicitly configured token.
2. An existing Secret.
3. Generation.

It SHALL NOT change on an upgrade that configures none. Signing every browser out is something an operator asks for, never something a redeploy causes.

#### Scenario: Default install has a console
- **WHEN** the chart is installed at defaults
- **THEN** the frontend and console backend pods run and the console is reachable on the ClusterIP Service `agentops-console`

#### Scenario: Enabling the console renders the CRs and one chart-owned workload
- **WHEN** the console is enabled and the release upgraded
- **THEN** the CRs and the Secret are applied, the reconcilers bring up the console backend and its Service, and the chart renders only the frontend Deployment and Service

#### Scenario: Opting out is clean
- **WHEN** `console.enabled=false` is applied to a running install
- **THEN** every console Deployment, pod and Service is removed, console-served Channels report `Served=False`, and every other pipeline keeps delivering

#### Scenario: Disabling is non-destructive to conversations
- **WHEN** `console.enabled` is flipped to false
- **THEN** the console workloads and Services are removed, referencing Channels report `Served=False`, and existing Conversations keep their other channel threads

#### Scenario: Redeploying does not sign anyone out
- **WHEN** an install whose UI token was generated is upgraded without configuring one
- **THEN** the token is unchanged and browser sessions established from it keep working

### Requirement: The console runs as two workloads, each its own failure domain
The console SHALL run as two Deployments, each with its own pod and image, separate from the manager, so that a console failure cannot affect signal ingest, dispatch or channel delivery.

| Workload | Replicas | Strategy | Why |
|---|---|---|---|
| console backend | 1 | `Recreate` | it holds the channel op loop, the browser live-stream connections and the multiplexed upstream feeds, which a second replica would split |
| Frontend | as configured, default 1 | rolling | it holds no state |

The console backend SHALL hold both manager identities in one pod, as the console does today. The frontend SHALL hold none.

#### Scenario: Console failure does not reach dispatch
- **WHEN** any console pod crashes or is OOM-killed
- **THEN** signal ingest, dispatch and channel delivery continue unaffected

#### Scenario: Two identities, one pod
- **WHEN** the console's ChannelAdapter and its SignalAdapter are both present
- **THEN** exactly one reconciler-owned Deployment exists for them, and the frontend pod holds neither identity

#### Scenario: The frontend scales
- **WHEN** the frontend is configured with two replicas
- **THEN** both serve the application and the console backend is still a single replica

#### Scenario: A failed frontend leaves delivery intact
- **WHEN** the frontend pod is deleted
- **THEN** the console backend keeps acknowledging ops and keeps its feeds

### Requirement: Chart values keep their prefix and gain origination and write controls
Values SHALL keep the `console.*` prefix and their existing meanings where they still apply: `name`, `channelName`, `port`, `auth`, `ingress`, `resources`.

The change SHALL add these values:

- `console.write.enabled`, default `true`.
- `console.signalSourceName`, default empty, resolving to `console.name` (`console` unless renamed).
- `console.metrics.url`, default empty — the optional metrics backend for historical windows.
- `console.defaultTheme` (`console-theming`).
- `console.modules.<id>.enabled`, default `true`, one per module `id`.

A module id that the build does not know SHALL fail the render and name the ids it does know.

`console.port` SHALL keep meaning the port a browser reaches, now the frontend Service's. `console.resources` SHALL apply to the console backend. The chart SHALL add `console.backend.image`, `console.frontend.image`, `console.backend.port`, `console.frontend.resources` and `console.frontend.replicas`.

`console.image` names the retired `agentops-console` image. A value set there SHALL be ignored and the post-install notes SHALL name the keys that replace it.

An existing install SHALL migrate with a chart upgrade and no edit to a Channel, a SignalSource or a Pipeline by hand. Pipelines already listing the console channel SHALL keep working. A values file that set only retained keys SHALL keep rendering what it rendered.

#### Scenario: Migration is a tag change
- **WHEN** an install running the previous console upgrades to the chart that renders two workloads
- **THEN** no CR is edited by hand, and pipelines already listing the console channel keep delivering to it

#### Scenario: A retired image value is not deployed
- **WHEN** a values file sets `console.image` to the retired repository
- **THEN** the render succeeds, the retired image is not deployed, and the notes name the replacement keys

#### Scenario: A module is switched off by value
- **WHEN** `console.modules.topology.enabled` is false
- **THEN** the console backend registers no `topology` module and the navigation has no entry for it

#### Scenario: An unknown module id fails the render
- **WHEN** `console.modules.topolgy.enabled` is set
- **THEN** the render fails and names the module ids it does know

### Requirement: The chart names the console's default look

The chart SHALL add `console.defaultLook`, whose default is `workspace`.

The value SHALL reach the console backend the way `console.write.enabled` does, as a key of the console `Channel`'s `config` with a `configSchema` property on the console `ChannelAdapter`. The console backend SHALL return it with the session.

A value that is neither `workspace` nor the retired `classic` SHALL fail the render and name `workspace`.

A value of `classic` SHALL NOT fail the render. The chart SHALL store it unchanged and SHALL say so in two places. The post-install notes SHALL carry a warning that `classic` was removed and `workspace` is in use.

The console backend SHALL log one line at start that names the ignored value and report `workspace` to the browser.

The chart fails where the browser falls back because they differ in who can fix the value.

- An operator writes the chart value and learns of a typo at once.
- A browser may hold a stored choice or a link from a build that registered a look this one does not, and must stay usable.

Changing the value SHALL NOT change any viewer's stored choice.

#### Scenario: The default renders

- **WHEN** the chart is rendered with no value for `console.defaultLook`
- **THEN** the console is told `workspace`

#### Scenario: An unknown value fails the render

- **WHEN** the chart is rendered with `console.defaultLook: sparkly`
- **THEN** the render fails and names `workspace`

#### Scenario: The retired look is warned about and ignored

- **WHEN** the chart is rendered with `console.defaultLook: classic`
- **THEN** the render succeeds, the notes carry a warning that `classic` was removed, the console backend logs the ignored value at start, and the session reports `workspace`

## ADDED Requirements

### Requirement: The console backend is the workload of the console's ChannelAdapter

The console's `ChannelAdapter` SHALL name the console backend image and a port, so the reconciler owns the console backend's Deployment and its Service, both named `agentops-console-backend`, and injects the derived channel token.

The `ChannelAdapter` carries the label `app.kubernetes.io/name: agentops-console`, which is how the manager gives the console its fixed name. The backend's ServiceAccount and Role are named `agentops-console-backend` too, from one chart helper, matching the workload and Service.

The console's `SignalAdapter` SHALL be `servedBy` that `ChannelAdapter`, own no workload, and have its derived signal token injected into the same pod.

The reconciler SHALL retire the legacy Deployment and Service `agentops-adapter-<console.name>` it owns once the backend takes its fixed name, so an upgrade leaves no orphan. It SHALL NOT delete a same-named object it does not control.

#### Scenario: An upgrade retires the old-named workload

- **WHEN** the console's `ChannelAdapter` reconciles after the rename to `agentops-console-backend`
- **THEN** the legacy Deployment and Service `agentops-adapter-<console.name>` it owns are deleted, the `agentops-console-backend` workload exists, and a same-named object it does not control is untouched

The frontend SHALL be rendered by the chart and SHALL be a static-file server with no server-side logic, serving the static application. Its configuration SHALL be one config file baked into the image.

The configuration SHALL serve the application, answer any path that is not an asset or an API path with the entry page, and proxy `/api` to Service `agentops-console-backend`. The browser SHALL reach one origin only, so no CORS header exists.

The frontend Deployment SHALL take no environment value. It SHALL probe `httpGet /healthz` on a health port of its own, never a `tcpSocket` on the page port.

Its `NetworkPolicy` SHALL admit that port with no source so the kubelet's probe from the node is not dropped.

The console backend SHALL read its settings from the console `Channel`'s `config` and receive its credentials through the `Channel`'s `credentialsSecretRef`, as today.

The `ChannelAdapter` SHALL declare `stateAccess`, so the console backend's derived channel token opens the state read surface. The chart SHALL NOT give the console backend a state-read credential of its own.

The console's token Secret SHALL carry the command credential as a key `commandToken` beside `uiToken` and `readerSalt`. The kubelet SHALL project it into the console backend pod as `AGENTOPS_CRED_<CHANNEL>_commandToken`.

The chart SHALL render the command credential once and use that value both for the manager's own Secret (`channel-output-only`) and for the `commandToken` key. A render test SHALL prove the two copies are equal, including on an upgrade that mints no new value.

#### Scenario: One pod holds both identities, the other holds none

- **WHEN** the two workloads are running
- **THEN** the console backend pod holds the derived channel token and the derived signal token, and the frontend pod holds neither

#### Scenario: The frontend is a static-file server with a probe the policy admits

- **WHEN** the chart is rendered with network policies enabled
- **THEN** the frontend container takes no environment, listens on 8080 and 8081, and probes `httpGet /healthz` on 8081, and its policy admits 8081 with no `from`

#### Scenario: The console backend holds the command credential
- **WHEN** the console backend pod's environment is inspected
- **THEN** it holds the command credential, the UI token and the reader salt, and the frontend pod holds none of them

#### Scenario: The two copies of the command credential are equal
- **WHEN** the chart is rendered at defaults, and again as an upgrade with an existing Secret
- **THEN** the `commandToken` key of the console's Secret equals the manager's command credential in both renders

#### Scenario: The console backend settings stay on the Channel
- **WHEN** the console's `Channel` is inspected
- **THEN** it carries the `config` and the `credentialsSecretRef` it carries today, and the `SignalSource` carries neither

### Requirement: The split carries a changelog upgrade entry

The release that splits the console into a backend and a frontend SHALL carry an entry in `docs/CHANGELOG.md`, newest first, marked BREAKING.

The entry SHALL name the retired image `agentops-console` and its replacements `agentops-console-backend` and `agentops-console-frontend`. It SHALL also name the renamed backend workload and Service, retired as `agentops-adapter-<console.name>`, and the leftover Deployment and Service an upgrade leaves behind.

It SHALL also name the retired `console.image` value, which is ignored.

The entry SHALL state what an operator does on upgrade and what stays untouched.

1. Upgrade the chart, with no edit to a Channel, a SignalSource or a Pipeline.
2. Point any Ingress or client at Service `agentops-console`, which is now the frontend's.
3. Move any caller of the browser API to `/api/<id>/...`.
4. The reconciler retires the leftover Deployment and Service `agentops-adapter-<console.name>` on its own. No manual deletion is needed.

#### Scenario: The entry names the retired image and the steps
- **WHEN** the release is cut
- **THEN** `docs/CHANGELOG.md` holds a BREAKING entry above the older ones that names `agentops-console`, both replacement images, the ignored `console.image` value and the operator steps
