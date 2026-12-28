## RENAMED Requirements

- FROM: `### Requirement: One service fans in every source the browser must not touch`
- TO: `### Requirement: The console backend fans in every source the browser must not touch`

## MODIFIED Requirements

### Requirement: The console backend fans in every source the browser must not touch
The console backend SHALL be a single Go service built from modules. It SHALL also be the workload of the console's channel adapter, so it consumes the console channel's ops.

It SHALL aggregate the console channel's ops, Kubernetes list/watch of configuration, the manager's state read surface for conversations and signals, the manager's activity stream, install facts (Deployments and pods), and the manager's signal and command surfaces, and serve the browser API.

The browser SHALL NOT hold Kubernetes credentials or reach the Kubernetes API, the manager, the activity stream or the console backend directly. It SHALL reach the console backend only through the frontend.

The console backend SHALL make no write to the Kubernetes API, and its Kubernetes access SHALL be read-only by construction.

Its only writes to the manager SHALL be the acknowledgement of each op, `POST /signal/inbound` (originate, and reply) and the conversation commands under `/command/*`, each through its own contract and its own credential.

#### Scenario: One upstream stream serves many browsers
- **WHEN** several browsers are connected
- **THEN** the console backend holds one activity-stream connection to the manager and multiplexes it, rather than one upstream connection per browser

#### Scenario: Two state feeds serve many browsers
- **WHEN** several browsers are connected
- **THEN** the console backend holds one conversation feed and one signal feed to the manager and multiplexes them, and resynchronises by relisting when the manager says its resume point is unknown

#### Scenario: No write path to the cluster
- **WHEN** any console backend endpoint is exercised, including origination, chat and the commands
- **THEN** no Kubernetes object is created, updated or deleted by the console backend

#### Scenario: The browser has no other door
- **WHEN** a browser or any pod other than the frontend dials the console backend
- **THEN** the connection does not complete

### Requirement: Reads are authenticated, writes require identity and can be disabled
Read access SHALL require a bearer token or a session established from it, UNLESS the deployment declares that authentication is performed upstream. The console backend SHALL decide this. The frontend SHALL hold no token and SHALL decide nothing.

Write actions — replying in a conversation, originating one, and the conversation commands — SHALL additionally require `console.write.enabled` and a resolved identity, taken from a trusted forward-auth header when present and recorded as the token identity otherwise.

An unconfigured token SHALL authorize nobody, and SHALL be indistinguishable from a wrong token.

The two states SHALL remain independent. An absent or empty token SHALL NEVER be interpreted as "authentication not required." Only an explicit declaration that an external authenticator fronts the console SHALL relax the token requirement.

When authentication is declared external, writes SHALL require an identity resolved from a forward-auth header and SHALL be refused when none resolves.

The token identity SHALL NOT be used as a fallback in that mode, because no token was proven and a write log naming one would assert something untrue.

Every write SHALL be logged with the resolved identity.

#### Scenario: Unconfigured is closed, not open
- **WHEN** no token is configured
- **THEN** every authenticated route is refused, and login failures do not reveal whether a token exists

#### Scenario: Viewer-only deployment
- **WHEN** `console.write.enabled` is false
- **THEN** the composer, the new-conversation action and every command are absent, and the console backend rejects each such request server-side

#### Scenario: Identity is carried, not assumed
- **WHEN** a trusted forward-auth header is present
- **THEN** that identity is recorded on the write and carried as the signal's sender or the command's actor

#### Scenario: External authentication admits the request
- **WHEN** the deployment declares authentication external and a request arrives with no bearer token
- **THEN** reads are served, because the declaration — not the absence of a credential — is what opened the door

#### Scenario: External authentication without identity is read-only
- **WHEN** authentication is declared external, writes are enabled, and a request carries no forward-auth identity header
- **THEN** the write is refused and no identity is invented, while reads continue to be served

#### Scenario: An empty token still closes a console that authenticates
- **WHEN** authentication is NOT declared external and the configured token is empty
- **THEN** every authenticated route is refused, exactly as when a token is set and a wrong one is presented

#### Scenario: The frontend decides nothing
- **WHEN** a request reaches the frontend with no token and no session, and authentication is not declared external
- **THEN** the frontend forwards it unchanged and the console backend refuses it

### Requirement: The set of trusted identity headers is a published interface

The identity headers the console reads from a fronting proxy are the interface
between the console and whatever authenticates in front of it.

That set SHALL be treated as published: it SHALL be documented for an
operator in full, in the order the console prefers them, on the
adopter-facing page that tells an operator how to expose the console.

The proxy sets the headers at the Ingress. The frontend SHALL forward every
identity header to the console backend with the value it received, and SHALL
NOT add, remove, rename or rewrite one.

The console backend SHALL trust the headers only because it
accepts requests from the frontend alone.

Changing the set — adding a header, removing one, or reordering
preference — SHALL be accompanied by the documentation change in the
same change, because an operator's proxy configuration is written from
that list.

A header the console trusts but the documentation omits is a header an
install will not strip, and a client-supplied copy of it then reaches
the console unopposed.

The console SHALL NOT gain a second, undocumented way to assert an identity.

#### Scenario: An operator configures a forward-auth proxy

- **WHEN** an operator configures a proxy to front the console
- **THEN** the documentation names every header the console will trust, so all
  of them can be set by the proxy and none accepted from a client

#### Scenario: A header is added to the trusted set

- **WHEN** the console is changed to read an additional identity header
- **THEN** the adopter-facing documentation of the set is updated in the same
  change

#### Scenario: The documented list is checked against the code

- **WHEN** the published list is compared to the console backend's own source
- **THEN** the two contain the same headers in the same order

#### Scenario: The frontend passes identity through

- **WHEN** a request arrives at the frontend carrying the identity headers the proxy set
- **THEN** the console backend receives the same headers with the same values

#### Scenario: The frontend invents no identity

- **WHEN** a request arrives at the frontend with no identity header
- **THEN** the console backend receives none, and the frontend has added none

## ADDED Requirements

### Requirement: The frontend forwards proxy and end-to-end headers

The frontend SHALL add the standard `X-Real-IP`, `X-Forwarded-For` and
`X-Forwarded-Proto` proxy headers, none of which is an identity header. `X-Forwarded-Proto` keeps the
scheme the Ingress reported, falling back to the scheme the frontend served the request on when no
value arrives.

`X-Real-IP` is overwritten with the direct peer's address, never a client-supplied value.
`X-Forwarded-For` appends the direct peer to any chain the client sent.

Every other end-to-end request header passes through unmodified as well.
The frontend forwards each header it does not itself set, except the hop-by-hop
headers HTTP defines (Connection, Keep-Alive and the like), which a proxy
consumes rather than forwards.

#### Scenario: The frontend adds proxy headers and consumes hop-by-hop ones

- **WHEN** a request arrives at the frontend carrying a `Connection` header and no `X-Forwarded-Proto`
- **THEN** the console backend receives an `X-Forwarded-Proto` set to the scheme the frontend served the request on, and the `Connection` header is consumed rather than forwarded

#### Scenario: The frontend overwrites X-Real-IP and appends X-Forwarded-For

- **WHEN** a request arrives at the frontend carrying a client-supplied `X-Real-IP` and `X-Forwarded-For`
- **THEN** the console backend receives `X-Real-IP` set to the direct peer's address and `X-Forwarded-For` with the direct peer appended to the client's chain

### Requirement: The frontend is the console's single entry

The frontend SHALL be the only workload an ingress or a port-forward reaches. It SHALL serve the application, answer any path that is not an asset or an API path with the application's entry page, and proxy every path under `/api` to the console backend.

| Content | Caching |
|---|---|
| Assets with a content hash in their name | cached for a long time and marked immutable |
| The entry page and the module manifest files | never cached |
| `/api` responses | not cached by the frontend |

The frontend SHALL carry the live stream unbuffered, so an event reaches the browser as it is sent. It SHALL hold no state, no token and no business logic.

The browser SHALL talk to the frontend alone, and the frontend SHALL proxy `/api` to the console backend server side. The application therefore makes no cross-origin call and the console backend sets no CORS header. The console backend SHALL NOT be exposed by an Ingress.

#### Scenario: A deep link opens the application

- **WHEN** a browser requests a route of the application that is not a file
- **THEN** the frontend answers with the entry page and the shell routes it

#### Scenario: A new release is picked up

- **WHEN** a new release is deployed and a browser reloads
- **THEN** it fetches the new entry page and new manifest files, and hashed assets it already holds are reused

#### Scenario: The stream is not held back

- **WHEN** the console backend sends a live event
- **THEN** the browser receives it without waiting for the response to end

#### Scenario: Unknown asset paths are not masked

- **WHEN** a browser requests a missing hashed asset
- **THEN** the frontend answers 404 and not the entry page
