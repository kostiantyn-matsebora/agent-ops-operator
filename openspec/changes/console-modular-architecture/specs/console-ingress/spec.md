## RENAMED Requirements

- FROM: `### Requirement: The backend is the reconciler-owned Service, never a chart-shipped one`
- TO: `### Requirement: The backend is the frontend Service and nothing behind it`

## MODIFIED Requirements

### Requirement: The backend is the frontend Service and nothing behind it
The Ingress SHALL route to the frontend's Service, named `agentops-console`,
on the configured port. It SHALL NOT route to the console backend, which only the frontend reaches.

The frontend is the console's single entry. It proxies `/api`, the live stream
included, to the console backend. The Ingress SHALL therefore need one rule per
hostname and no path rule for the API.

#### Scenario: Ingress points at the reconciler's Service
- **WHEN** the console Ingress is rendered
- **THEN** its backend names the frontend Service `agentops-console` and no rule names the console backend's Service `agentops-adapter-<name>`

#### Scenario: The API needs no second rule
- **WHEN** a browser behind the Ingress requests `/api` and opens the live stream
- **THEN** both are served through the same Ingress rule as the application

### Requirement: Only root-path hosting is offered, and a non-root path fails loudly
The single-page application is built to be served from the root of a hostname and emits absolute asset URLs.

The chart SHALL therefore accept `path` and `pathType` but SHALL FAIL the render when `path` is anything other than the root, stating that the console must be served at the root of its hostname.

A configuration that cannot work SHALL NOT render successfully and break at first page load.

#### Scenario: Root path renders
- **WHEN** `path` is left at its default
- **THEN** the Ingress rule serves the root path with the configured `pathType`

#### Scenario: Sub-path hosting is refused at render time
- **WHEN** an operator sets `path` to a sub-path such as `/console`
- **THEN** the render fails explaining that the console must be served at the root of a hostname, and no Ingress is produced
