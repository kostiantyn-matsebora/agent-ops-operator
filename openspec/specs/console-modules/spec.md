# console-modules Specification

## Purpose

How the console is assembled from modules. A module is one directory holding two components, its backend component in the console backend and its UI component in the frontend.

The shell hosts the UI components, the console backend registers the modules, and the browser loads only the ones the console backend names.

The capability also states the five rules that keep a module extractable and the check that enforces them.

## Requirements

### Requirement: The console is a shell and five modules

The console SHALL be built from a shell, the BFF core and modules. The first modules SHALL be `overview`, `queues`, `config`, `topology` and `conversations`.

Each behaviour of the console SHALL belong to exactly one of them.

| Owner | Holds |
|---|---|
| Shell (frontend) | navigation, the look and theme switch, the module loader, the live-update subscription |
| BFF core (console backend) | login, session and identity headers, the module registry and manifest endpoint, the one read-only Kubernetes client and the manager client, which modules reach only through their own `source` |
| `overview` | install facts, versions, the problem rollup, and history charts only when a metrics backend is configured |
| `queues` | the work and delivery queues, stalled flags and active cooldowns |
| `config` | the configuration browser, its inventories, cross-checks and YAML |
| `topology` | the graph views, traffic, scoping and replay |
| `conversations` | list, thread, composer, commands, unread state, bulk actions, the signals view with its routing state, and the console channel's inbox |

#### Scenario: A behaviour has one owner

- **WHEN** any console capability is audited
- **THEN** it is owned by the shell, by the BFF core or by exactly one module, and no behaviour is owned by two

#### Scenario: History is part of overview

- **WHEN** no metrics backend is configured
- **THEN** the overview module offers no history charts and states that longer windows are unavailable

#### Scenario: The shell works with one module

- **WHEN** only one module is registered
- **THEN** the shell and the BFF core serve login, navigation and that module, and nothing else fails

### Requirement: A module is one directory holding its backend component and its UI component

A module SHALL live in one directory that holds both its backend component and its UI component. Neither component SHALL import the other's source. They SHALL meet only through the module's HTTP routes.

One directory SHALL be able to build two images, one for the console backend and one for the frontend. Each image SHALL contain only its own components of every module.

#### Scenario: A module's two components sit together

- **WHEN** a developer opens the directory of the `queues` module
- **THEN** it holds the backend code and the UI code for queues and no code of another module

#### Scenario: The console backend image holds no UI code

- **WHEN** the console backend image is inspected
- **THEN** it contains no UI source or built assets, and the frontend image contains no backend code

### Requirement: A module declares itself in a manifest

A module's UI component SHALL export a manifest with these fields.

| Field | Meaning |
|---|---|
| `id` | the module's name, unique and equal to its backend registration |
| `routes` | each route the module serves, with the permission it needs |
| `nav` | each navigation entry, with a label, a target route and an order |
| `permissions` | every permission the module's routes use |
| `sdk` | the range of SDK versions the module supports |
| `load` | a function that returns the module's pages |

Whether a module is enabled is not a manifest field. The chart value `console.modules.<id>.enabled` (`console-deployment`) names the module by its `id`.

The shell SHALL read routes, navigation and permissions from the manifest alone. A module SHALL NOT register a route or a navigation entry by any other means. The shell's secondary navigation for the shipped `conversations` and `config` modules is the one bounded exception, named in the scenario below, which an extraction follow-up removes.

#### Scenario: Navigation comes from manifests

- **WHEN** the shell builds its navigation
- **THEN** each entry comes from a registered module's manifest and the shell holds no entry of its own for a module

#### Scenario: The shell's secondary navigation for two modules is a bounded coupling

- **WHEN** the shell draws the secondary navigation of the `conversations` and `config` modules
- **THEN** `NavPanel` and `ConversationScopes` name those two shipped modules directly, which is the documented gap an extraction follow-up removes, and a new module's primary navigation still comes only from its manifest

#### Scenario: A route outside the manifest does not exist

- **WHEN** a module's page is not declared in its manifest
- **THEN** the shell has no route to it

### Requirement: The console backend names the modules and an absent module never loads

The BFF core SHALL serve the list of registered modules at `GET /api/modules`. Each entry SHALL carry the module's `id`, its version, the SDK range it supports and the permissions its routes need.

Every route of a module SHALL live under `/api/<id>/`, where `<id>` is the module's id. The shell's own routes SHALL live under `/api/` outside every module's prefix.

The shell SHALL load a module only when the list names it and the frontend build contains its manifest. A module the console backend does not name SHALL NOT be fetched, routed or shown in navigation.

```json
{
  "sdk": "1.0.0",
  "modules": [
    {"id": "overview", "version": "1.0.0", "sdk": "^1.0.0", "permissions": ["read"]},
    {"id": "conversations", "version": "1.0.0", "sdk": "^1.0.0", "permissions": ["read", "write"]}
  ]
}
```

#### Scenario: A disabled module is absent

- **WHEN** an install disables the `topology` module
- **THEN** the list omits it, the navigation shows no entry for it and its code is never fetched

#### Scenario: A listed module with no UI is named, not loaded

- **WHEN** the console backend lists a module whose manifest the frontend build lacks
- **THEN** the shell skips it and records the module id and the reason in the browser console

#### Scenario: A disabled module's routes answer a named refusal

- **WHEN** a request reaches the route of a module that is not registered
- **THEN** the BFF core answers 404 with the error `module_disabled` and the module id

### Requirement: The shell loads a module only through its manifest

The shell SHALL obtain a module's pages only by calling the manifest's `load` function. The shell SHALL NOT import a module, name its files or know where its code comes from.

A module's code SHALL load on first use as a separate chunk. A module the viewer never opens SHALL NOT be downloaded.

This SHALL leave the source of a module replaceable, so that a later change can serve a module from another origin by changing its `load` function alone.

#### Scenario: A module loads on first visit

- **WHEN** a viewer opens a module's route for the first time
- **THEN** the module's chunk is fetched then, and no module the viewer has not opened is fetched

#### Scenario: The loader is the only seam

- **WHEN** the way a module is loaded changes
- **THEN** no shell file and no module file other than that module's manifest changes

### Requirement: A module that fails to load is contained

A module that fails to load, or throws while rendering, SHALL show an error naming the module in its own route. The shell, the navigation and every other module SHALL keep working.

#### Scenario: One chunk fails

- **WHEN** a module's chunk cannot be fetched
- **THEN** its route shows the module id and the reason, and other routes still open

### Requirement: The UI SDK is the module's only dependency on the console

The console SHALL ship a versioned SDK package. It SHALL provide the theme tokens and theme context, the look context, an API client that talks only to the console backend, the session, the live-update subscription and the manifest types.

A module SHALL declare the SDK range it supports. The shell SHALL refuse a module whose range excludes the shell's SDK version, name the module and both versions in the refusal, and keep running.

#### Scenario: An incompatible module is refused by name

- **WHEN** a module supports SDK `^2.0.0` and the shell provides `1.4.0`
- **THEN** the shell does not load the module and records that module `X` needs `^2.0.0` but the shell provides `1.4.0`

#### Scenario: The client reaches only the console backend

- **WHEN** a module requests data through the SDK client
- **THEN** the request goes to the console backend and to no other origin

### Requirement: Rule a, one workspace package per module with shared libraries as peers

Each module's UI component SHALL be one workspace package. The component library, the UI framework, the router and the query library SHALL be peer dependencies of it and never bundled into it.

#### Scenario: Shared libraries are not bundled

- **WHEN** a module is built standalone
- **THEN** its output contains none of the peer libraries

### Requirement: Rule b, a module imports only the SDK

A module SHALL depend on the console only through the SDK (`The UI SDK is the module's only dependency on the console`) and its peer dependencies. It SHALL NOT import shell internals or another module.

#### Scenario: A cross-module import fails the check

- **WHEN** the `queues` module imports a file of the `conversations` module
- **THEN** the module check fails and names both modules and the file

### Requirement: Rule c, styles are self-contained and use tokens only

A module's styles SHALL be scoped to the module. A module SHALL NOT ship global CSS or import a stylesheet for its side effect. It SHALL take every colour from the theme tokens (`console-theming`). While one theme ships, the selector parse accepts a bare element selector and a module may read the shared `ao-*` classes — the bounded gap the scenario names, which the theming follow-up closes.

#### Scenario: A global rule fails the check

- **WHEN** a module ships a rule that targets an element outside its own root
- **THEN** the module check fails and names the module and the rule

#### Scenario: One theme ships, so the colour seam is bounded

- **WHEN** only the `default` theme is registered
- **THEN** the theme-owned `--ao-` colour tokens and the shared `ao-*` classes a module reads are the documented gap a second theme closes, and rule c's selector parse accepts a bare element selector until the theming follow-up tightens it

### Requirement: Rule d, the manifest declares routes, navigation and permissions and the shell owns the router

A module SHALL declare its routes, navigation entries and permissions in its manifest. The shell SHALL own the router and mount the module's routes under it.

A module SHALL NOT create a router, change the address bar outside its mounted routes or add a navigation entry at run time.

#### Scenario: A module cannot mount its own router

- **WHEN** a module creates a router of its own
- **THEN** the module check fails and names the module

### Requirement: Rule e, state and data go through the SDK

A module SHALL fetch data, subscribe to live updates and read the session only through the SDK. It SHALL NOT keep a global store of its own and SHALL NOT open a connection to the console backend itself.

#### Scenario: A private connection fails the check

- **WHEN** a module opens its own live-update connection
- **THEN** the module check fails and names the module

### Requirement: A check builds each module standalone and enforces the five rules

A required check SHALL build each module's UI component on its own, with the SDK and the declared peer dependencies installed and no shell and no other module present. It SHALL also assert rules a to e over that component's source.

A failure SHALL name the module and the rule. A UI component that does not build alone, or that breaks a rule, SHALL fail the build.

The existing layer-boundary check SHALL be kept and generalised. The model layer SHALL import no presentation. A look SHALL import no other look. The SDK SHALL import no module and no look.

#### Scenario: A module builds alone

- **WHEN** the check runs on a module that follows the rules
- **THEN** the module builds with no other module present and the check passes

#### Scenario: A rule failure names its rule

- **WHEN** a module imports shell internals
- **THEN** the check fails with the module id and rule b

#### Scenario: The generalised boundary holds

- **WHEN** a look imports another look, or the model layer imports the component library
- **THEN** the check fails and names the file

### Requirement: A module's permissions are enforced on both sides

The shell SHALL hide a route and a navigation entry whose permission the session lacks. The console backend SHALL refuse the matching request with 403 naming the permission. A hidden route SHALL NOT be the only protection.

Permissions SHALL be `read` and `write`. `write` SHALL be granted only when writes are enabled and the request carries a resolved identity.

#### Scenario: A viewer without write sees no write control

- **WHEN** writes are disabled
- **THEN** no module offers a write control, and the console backend refuses a write request with 403 naming `write`

### Requirement: The console backend is built from components in one layout

The console backend SHALL be a set of components. They are the console signal adapter, the console channel adapter, the BFF core and one backend component per module.

Each module's backend component and each adapter component SHALL be a directory with these packages.

| Package | Holds |
|---|---|
| `contract` | the commands, queries, results and plain data the component offers. The only package another component may import |
| `trigger` | the component's HTTP routes and live-update publishers |
| `handler` | one command or query each, holding no rule of its own |
| `domain` | the rules, over plain data |
| `source` | the component's readers of and clients for an upstream system. The console backend owns no state of its own |

Each component SHALL have one composition entry that registers its routes and receives the services it needs. The console backend's `main` SHALL read configuration, open the BFF core and call each enabled component's entry.

#### Scenario: A module composes itself

- **WHEN** the console backend starts with one module enabled
- **THEN** only that module's routes exist and the console backend starts without the others

#### Scenario: The console backend stores nothing

- **WHEN** the console backend restarts
- **THEN** it rebuilds every view from the manager and from Kubernetes and loses nothing that a person entered

### Requirement: Backend components talk only through contracts

A backend component SHALL reach another backend component only through that component's `contract` package. It SHALL NOT import another component's internals.

| From | To | Through | Carries |
|---|---|---|---|
| Console channel adapter | `conversations` module | the module's `contract` | the console channel's ops, so notices and transcript updates reach the UI |
| `conversations` module | console signal adapter | the adapter's `contract` | the user's typed input |

The `conversations` module SHALL send the user's input through the signal adapter component's contract and SHALL NOT post to the manager directly. The two adapter components SHALL NOT call each other.

#### Scenario: A channel op reaches the transcript through a contract

- **WHEN** the console channel adapter receives a notice op
- **THEN** it hands the op to the `conversations` module through that module's `contract` package and imports nothing else of it

#### Scenario: Input goes out through the signal adapter

- **WHEN** a person sends a message from the conversations UI
- **THEN** the `conversations` module calls the signal adapter component's `contract` and makes no call of its own to `/signal/inbound`

#### Scenario: The adapters do not touch

- **WHEN** the console channel adapter imports the console signal adapter, or the reverse
- **THEN** the import check fails and names the file, the line and the rule

### Requirement: A layering table and an import check keep the console backend's boundaries

One machine-readable table SHALL list each backend component, each layer and the allowed imports. An import check SHALL fail the build when a package imports upward, imports another component's package other than its `contract`, or belongs to no component.

The table and the check SHALL be the ones `manager-module-boundaries` defines (the import check script under `.github/scripts/` that reads `layering.json`), one implementation parameterised by root.

The layering table SHALL name the dependency rules between backend components above, and the check SHALL enforce them. A violation SHALL be reported with the file, the line and the rule.

#### Scenario: A forbidden edge fails

- **WHEN** one module's handler imports another module's `domain` package
- **THEN** the import check fails and names the file, the line and the rule

#### Scenario: One table, two roots

- **WHEN** the check runs for the manager and for the console
- **THEN** both read a layering table at their own root and apply the same rules

### Requirement: A module reaches a backend only through its own source, and Kubernetes access is read-only by construction

A module SHALL reach the manager, Kubernetes or any other backend only through a `source` it owns.

For Kubernetes and the manager, that `source` SHALL wrap the one client the BFF core builds.

A source SHALL expose only the operations its module needs.

The Kubernetes source SHALL expose get, list and watch and no other operation. A module SHALL have no way to create, update or delete a Kubernetes object, whatever grants the account holds.

Every write SHALL go to the manager, through the identity the manager defines for that write.

#### Scenario: No write operation exists

- **WHEN** the Kubernetes source's operations are listed
- **THEN** they are get, list and watch, and a module that calls any other fails to compile

#### Scenario: A write goes to the manager

- **WHEN** a person closes a conversation
- **THEN** the conversations module sends a command to the manager and writes no Kubernetes object

### Requirement: A new backend needs no change to the shell

A module that fronts a new backend SHALL add its own module directory, its `source` for that backend, its routes under `/api/<id>/` and its manifest. Registering it SHALL NOT change the shell, the BFF core, the frontend server or another module.

The module SHALL hold the credential for its backend. The browser SHALL never reach that backend directly.

#### Scenario: A module is added without shell edits

- **WHEN** a module for a new backend is added and registered
- **THEN** the list at `/api/modules` names it, its routes answer under `/api/<id>/` and no shell file and no BFF core file has changed
