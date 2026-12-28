# console-application Specification

## Purpose

What the agent-ops console IS as an application: two containers.

- The backend is one Go service, the console's channel and signal adapter and the browser API (BFF), composed of optional modules.
- The frontend is a static server and an `/api` proxy, the single entry holding no credential.

The backend fans in every source a browser must not touch.

- The Kubernetes CR watch.
- The manager's activity stream.
- Install facts.
- The channel and signal contracts.

It serves a read-mostly browser API over snapshots and one cursored stream.

It covers the views that answer "is this install healthy" (overview, queues, configuration browser), how agent output is rendered as structure rather than text, and the authentication decision: reads behind a token or an external authenticator, writes behind a resolved identity and a flag.

Its DEPLOYMENT is `console-deployment`, its exposure `console-ingress`, and its place in the adapter contract `console-adapter`. This capability is the application itself.

## Requirements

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

### Requirement: Snapshots are authoritative and the stream carries cursors
The console backend SHALL serve a snapshot endpoint per view and a single SSE stream carrying configuration deltas, state deltas from the manager's state read surface, activity events and transcript appends, each with a monotonic cursor.

The browser SHALL treat snapshots as authoritative and re-fetch on RESYNC. A missed event SHALL cost staleness, never a wrong screen. First connect and reconnect SHALL follow the same path.

**A DELTA CARRIES ITS OBJECT, AND IS APPLIED.** An event SHALL carry the changed object as the console would have fetched it, and the browser SHALL apply it to what it already holds.

Re-fetching on every delta was the mechanism, and it cost a request and a blank page per change while the answer was already on the wire.

A snapshot stays AUTHORITATIVE, which is what makes applying safe. A resync replaces applied state wholesale, so an applier that is ever wrong is corrected by the next reconnect rather than persisting.

#### Scenario: A sleeping tab converges
- **WHEN** a browser is disconnected while many changes occur, then reconnects
- **THEN** it receives a resync, re-fetches snapshots, and its rendered state equals a cold load

#### Scenario: A delta updates the view without a request
- **WHEN** a watched object changes while a view holding it is open
- **THEN** the view updates from the event, and no snapshot is re-fetched

#### Scenario: The wire format survives CRD evolution
- **WHEN** a CRD gains fields
- **THEN** the browser renders the fields it knows and ignores the rest, exactly as it does from a snapshot

### Requirement: The overview page reports the installation and what is wrong with it
The console backend SHALL serve an overview covering:

- Chart version and `appVersion`.
- The manager's image, readiness, replica state and uptime.
- Every adapter with its image, readiness, port and served-CR count.
- Every runtime image.
- `MAX_ACTIVE_CONVERSATIONS` against runtime pods in use.
- Active conversations and queued inputs.

It SHALL also serve a rollup of EVERY condition across every watched kind
that is not `True`, newest first, each linking to its object.

Each rollup row SHALL carry the time its condition has held since, where
the object reports one, so the operator can tell a fresh failure from one
that has stood for days without opening the object.

#### Scenario: Health is answerable on one page
- **WHEN** any component reports a failing condition, or a pod is not ready
- **THEN** it appears in the overview's problem rollup with its reason, without the operator visiting another page

#### Scenario: Versions are concrete
- **WHEN** the overview is loaded
- **THEN** it names the image and version of the manager, every adapter and every runtime present in the namespace

#### Scenario: A stale failure is distinguishable from a fresh one
- **WHEN** two conditions appear in the rollup, one that started seconds ago and one that has held for days
- **THEN** each row shows its own condition's start time, and the newest-first order matches what the rows display

### Requirement: Queue state is a first-class view that separates queued from stalled
The console SHALL present work and delivery queues as their own view, keeping the two distinct:

- **Work queue** — conversations waiting for a runtime slot against `MAX_ACTIVE_CONVERSATIONS`, and inputs waiting behind an inflight run because dispatch is strictly serial per conversation.
- **Delivery queue** — channel ops queued for an adapter to claim, and ops claimed but not completed, per adapter.

Every entry SHALL carry an age, and the view SHALL flag stuck items
explicitly, rather than leaving the operator to compare timestamps:

- Ops queued with nothing claiming them.
- Ops claimed and never completed beyond a threshold.
- Conversations inflight far beyond typical run duration.

Active cooldowns SHALL be shown here, because a suppressed signal lane is otherwise indistinguishable from an idle one.

Each row SHALL link to the conversation, adapter or pipeline it concerns.

#### Scenario: A backlog is distinguishable from a stall
- **WHEN** ops are queued and being claimed and completed with steady turnover
- **THEN** the view shows depth without flagging a fault
- **WHEN** ops are queued and nothing claims them, or claimed items age past the threshold
- **THEN** the view flags the responsible adapter as stalled

#### Scenario: Capacity exhaustion is named as such
- **WHEN** runtime slots in use equal `MAX_ACTIVE_CONVERSATIONS` and conversations are waiting
- **THEN** the view reports the ceiling as the cause, distinguishing it from a hung runtime

#### Scenario: Suppression is visible
- **WHEN** a signal lane is in cooldown
- **THEN** the view shows the active cooldown, so an idle-looking lane is not mistaken for a healthy one

#### Scenario: Queue state stays live without a new browser connection
- **WHEN** queue depths change
- **THEN** the view updates over the stream the browser already holds, and per-conversation queueing derives from the CR watch rather than polling

### Requirement: A metrics backend extends history and is optional
The console SHALL support an optional metrics backend query URL. When configured, it SHALL serve time ranges beyond the activity buffer as aggregates read from that backend, and SHALL label them as aggregate — rates, percentiles and depths carrying no per-item identity.

This is so a long window is never mistaken for the exact per-hop record.

The console SHALL store no time series of its own, and SHALL remain fully functional with no backend configured, offering buffer-length windows and stating that longer ones are unavailable rather than rendering empty charts.

#### Scenario: Optional, not required
- **WHEN** no metrics backend is configured
- **THEN** every view works, and only windows longer than the buffer are unavailable, with the reason stated

#### Scenario: History without storage
- **WHEN** a backend is configured and a long window is requested
- **THEN** the aggregates are read from it, and the console persists nothing

#### Scenario: Aggregate is not mistaken for detail
- **WHEN** a historical window is displayed
- **THEN** it is labeled as aggregate, and per-item drill-down is offered only within the range the activity buffer covers

### Requirement: The configuration browser renders and cross-checks every CR
The console backend SHALL list every `agentops.dev` kind with a per-kind summary, and offer a detail view carrying conditions, the full spec, the raw YAML, and inbound references.

It SHALL surface cross-object findings — references resolving to nothing, SignalSources no Pipeline claims, Channels whose adapter is absent, `configSchema` violations, and profiles whose `runtimeRef` resolves to nothing (including the case where it names none and no `AgentRuntime` called `default` exists).

Findings sourced from a reconciler condition SHALL be presented as such. Findings the console derives by cross-reference SHALL be marked as the console's own. Configuration SHALL be read-only.

#### Scenario: YAML matches the cluster
- **WHEN** a CR's detail view is opened
- **THEN** the YAML shown is equivalent to `kubectl get <kind> <name> -o yaml`

#### Scenario: Silent misconfiguration becomes visible
- **WHEN** a SignalSource is claimed by no Pipeline, or a Channel names a nonexistent adapter
- **THEN** the configuration view reports it with the reason, distinguishing reported conditions from console-derived findings

#### Scenario: No editing
- **WHEN** any configuration view is used
- **THEN** no endpoint exists to modify a CR

### Requirement: The transcript renders agent output as structure, not as raw text

The console SHALL parse the block grammar out of an agent-reported body and
render it as interface elements: the title as a heading, named sections as
labelled sections, and the folded region behind a disclosure control that is
collapsed by default.

IT PARSES THE SAME CHARACTERS WHEREVER THEY COME FROM — a live message, or
`status.runs[].result` read back when a transcript is rebuilt. A conversation
reopened after a restart SHALL therefore render exactly as it did live.

Rendering SHALL compose elements. No string SHALL be handed to the DOM as
markup, so the application continues to need neither a markup parser nor a
sanitizer for message content.

A body with no recognized tag SHALL render as text, as it does today.

A `signal` SHALL NOT be parsed. Its structured fields render as a card — the
source stated plainly, labels as a table, the payload behind its own control.

#### Scenario: A long answer opens with its conclusion

- **WHEN** an agent answer carrying a fold is displayed in a conversation
- **THEN** the title and named sections are visible, and the detail is behind a
  collapsed control

#### Scenario: Markup in text is still never markup

- **WHEN** any block's text contains tag-shaped characters
- **THEN** they display as characters, and nothing is interpreted as markup

#### Scenario: Unstructured messages still render

- **WHEN** a message carries prose with no tags
- **THEN** the console renders it as text, unchanged from today

#### Scenario: History survives a restart

- **WHEN** the console restarts and a reader reopens an earlier conversation
- **THEN** its agent answers render with their titles, sections and folds,
  because the transcript is rebuilt from the text the agent wrote

#### Scenario: An event card is not an answer

- **WHEN** a signal opens a conversation
- **THEN** the reader sees which source it came from without expanding
  anything, and its payload does not fill the view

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

### Requirement: The frontend forwards proxy and end-to-end headers

The frontend SHALL add the standard `X-Real-IP`, `X-Forwarded-For` and `X-Forwarded-Proto`
proxy headers, none of which is an identity header. `X-Forwarded-Proto` keeps the scheme the
Ingress reported, falling back to the scheme the frontend served the request on when no value
arrives.

`X-Real-IP` is overwritten with the direct peer's address, never a client-supplied value.
`X-Forwarded-For` appends the direct peer to any chain the client sent.

Every other end-to-end request header passes through
unmodified as well, except the hop-by-hop headers HTTP defines, which a proxy
consumes rather than forwards.

#### Scenario: The frontend adds proxy headers and consumes hop-by-hop ones

- **WHEN** a request arrives at the frontend carrying a `Connection` header and no `X-Forwarded-Proto`
- **THEN** the console backend receives an `X-Forwarded-Proto` set to the scheme the frontend served the request on, and the `Connection` header is consumed rather than forwarded

#### Scenario: The frontend overwrites X-Real-IP and appends X-Forwarded-For

- **WHEN** a request arrives at the frontend carrying a client-supplied `X-Real-IP` and `X-Forwarded-For`
- **THEN** the console backend receives `X-Real-IP` set to the direct peer's address and `X-Forwarded-For` with the direct peer appended to the client's chain

### Requirement: The frontend is the console's single entry

The frontend SHALL be the only workload an ingress or a port-forward reaches. It SHALL serve the application, answer any path that is not an asset or an API path with the application's entry page, and proxy every path under `/api` to the console backend.

The browser SHALL talk to the frontend alone, so the application makes no cross-origin call and the console backend sets no CORS header. The console backend SHALL NOT be exposed by an Ingress.

| Content | Caching |
|---|---|
| Assets with a content hash in their name | cached for a long time and marked immutable |
| The entry page and the module manifest files | never cached |
| `/api` responses | not cached by the frontend |

The frontend SHALL carry the live stream unbuffered, so an event reaches the browser as it is sent. It SHALL hold no state, no token and no business logic.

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
