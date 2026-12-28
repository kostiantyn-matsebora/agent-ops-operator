## Why

The console is one container doing two jobs. It is the backend a browser talks to, which is also the console's channel adapter, and it hosts the single-page application.

That shape has two limits.

| Limit | Effect |
|---|---|
| The process a browser reaches holds every identity and serves every file | The application cannot be served, scaled or exposed without the process that holds the credentials |
| The UI is a fixed set of pages per look | A feature that only some installs want has nowhere to plug in without changing every look |

Two optional features are planned, a visual editor of pipelines and coordinators and a control plane. Each will have its own backend that changes state. The console has to be ready to host them before either is built.

This change depends on `channel-output-only` (#590). That change removes the channel adapter's write role, so the console's channel side only consumes its queue and the backend writes through other identities.

## What Changes

- **BREAKING** The console becomes two containers.
  - **Console backend.** The only thing the UI talks to. It is also the workload of the console's channel adapter, so it consumes the console channel's outbound queue and acknowledges. It serves the console's signal adapter too, as the console does today.
  - **Frontend.** Serves the application and is the single entry point, proxying `/api` to the console backend.
- The console backend is a modular monolith in the layout of the manager refactor. It reads the manager, reads Kubernetes read-only, and sends all writes to the manager through the identities `channel-output-only` defines.
- A console message is an ordinary signal. The console backend posts it as the console's signal adapter, the manager routes it, and every bound channel adapter receives it, the console's own included.
- The console backend and the frontend are built from modules. A module is one directory that holds two components, its backend component in the console backend and its UI component in the frontend.
- The five existing UI areas become the first modules: overview, queues, config, topology and conversations.
- A module is optional. It appears only when the console backend registers it, so an absent module never loads.
- The frontend gets a shell, a versioned SDK and a module manifest. Modules load as lazy chunks through a loader that can later load a separate remote without changing a module.
- Theming becomes a contract: a theme is a named token set in a registry, and modules use tokens only.
- The `classic` look is removed. The look registry stays with one look. An install that names `classic` gets a warning and the default.
- Every edge gets a NetworkPolicy and an identity. The frontend holds no token, the console backend holds read-only grants, and the console backend admits only the frontend.
- One directory can build two images, so a module's console backend and UI code stay together. This extends the component inventory.

### Templates chosen

| Side | Template | Source |
|---|---|---|
| Console backend | The layering and module layout of `manager-modulith` (#584), itself taken from `ardanlabs/service` | https://github.com/ardanlabs/service |
| Console frontend | A custom shell, SDK and module manifest. Modules are lazy chunks behind a loader seam | no off-the-shelf template fits, see D15 |
| Later remote modules | Module Federation through the Vite plugin, deferred | https://github.com/module-federation/vite |

The design records what was considered and rejected, and why, in D15.

**Out of scope:** the Builder and Control plane modules and their backends, Module Federation, egress policies, and any other behaviour change.

## Capabilities

### New Capabilities

- `console-modules`: the module contract on both sides. A manifest, a registry, optional modules, the rules that keep a module extractable, and the check that enforces them.
- `console-theming`: the theme contract, the registry of themes, how a theme is chosen, and the guard that keeps modules on tokens.
- `console-network-identity`: the console's two workloads, the flow each edge may carry and the identity each holds.

### Modified Capabilities

- `console-application`: the service that fans in sources is now the console backend, and the application is served by a separate frontend.
- `console-adapter`: the console's adapter is the console backend process, consume-only on the channel side.
- `console-looks`: the `classic` look is removed, and the requirements that compare looks reduce to one.
- `console-deployment`: two workloads, the split of Kubernetes grants and the chart values for each.
- `console-ingress`: the backend is the frontend Service.
- `console-workspace-look`: the pages come from modules.
- `console-chat-layout`: the four-column requirement goes, replaced by one that does not name a look.

The design audited every `console-*` spec and settled this list.

## Impact

**Code**

- `platform/console`: split into the console backend and the frontend, with modules under it.
- `.github/components.sh`, `.github/docker/` and the release workflows: one directory, two images.
- The chart: the frontend, the console backend's reconciler-owned workload and its Role, NetworkPolicies, the ingress backend and the values.
- `platform/console/ui/e2e`, `screenshots` and `demo`: they run against the frontend and the console backend.

**Reference docs made untrue**

- `docs/console.md`, `docs/concepts.md`, `docs/configuration.md`, `docs/security.md`, `docs/testing.md`
- `docs/CHANGELOG.md`, with the upgrade steps and the removed `classic` look
- `.claude/rules/structure.md`, `terminology.md` and `invariants.md`
- `.claude/rules/retired-vocabulary.md` and `.github/retired-vocabulary.json`, for the retired image string and the `classic` look

**Adopter site made untrue**

- The landing page, `docs/introduction.md`, `docs/getting-started.md` and `docs/installation.md`
- `docs/console-guide.md`, and the screenshots and demo of the console

**Compatibility**

- The image `agentops-console` is replaced by two images. The chart migrates the release.
- An install that names `classic` as its default look keeps rendering and falls back to the default.
- It starts only after `channel-output-only` lands.
