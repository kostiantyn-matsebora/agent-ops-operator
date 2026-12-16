# signal-adapter-contract

## Purpose

The inbound-only HTTP contract between the manager and out-of-process signal adapters: one normalized-signal ingestion endpoint, plus source listing, cursor state, and status reporting — all authenticated with type-scoped derived tokens so adapters need no Kubernetes access.

## Requirements

### Requirement: A missing correlation id is rejected, never synthesized

The manager SHALL NOT mint, derive or default an `initiationId` for any inbound signal. A signal arriving without one SHALL be rejected with `4xx` at `POST /signal/inbound`, the response naming the missing field.

A `1.x` adapter during rollout gets the same answer — a loud contract violation, never a silently merged conversation.

The specification's COMPAT section SHALL state this rule: there is no compatibility shim, because a manager-synthesized id would re-mint grouping policy in the manager, which this contract forbids.

Replacing `fingerprint` with `initiationId` was a MAJOR move. The changelog SHALL record the replacement under version `2.0.0`, whatever later additive versions the page carries.

#### Scenario: A 1.x adapter is refused loudly

- **WHEN** an adapter posts a signal carrying the retired `fingerprint` and no `initiationId`
- **THEN** the manager responds `4xx` naming `initiationId`, creates nothing, and synthesizes no id

#### Scenario: The contract names its own break

- **WHEN** a reader opens the published specification
- **THEN** the changelog records the `fingerprint` → `initiationId` replacement under `2.0.0`, and the COMPAT section states that a missing id is rejected rather than repaired

### Requirement: The id is the sender's, never the manager's

Every signal adapter MUST supply its own `initiationId`, one rule for every lane, in one of two ways:

| Way | Means |
|---|---|
| minted | where the sender's aggregation happens — one id per "one problem" as the sender defines it, the same recurring problem reusing the same id |
| propagated | a round trip handed back a manager-issued `correlationId` — the sender or external system carries it, and the adapter passes it on VERBATIM, no re-derivation, no transformation |

The manager never determines an id and MUST treat every `initiationId` opaquely, whatever its provenance: pure equality, no parsing, no branch on the lane.

Chat is an instance of this rule, not a special lane. A fresh human request is its own aggregation unit (a fresh mint), and a reply in a bound thread is the propagation case — the thread carries the manager-issued id back. `chat-signal-origination` states both concretely.

#### Scenario: A chat reply routes by the propagated id

- **WHEN** a `chat` signal carries as `initiationId` the `correlationId` the manager stamped on an open conversation's thread binding
- **THEN** equality routing appends it to that conversation, through the same rule every other signal routes by

#### Scenario: An external system's round-trip response lands on its conversation

- **WHEN** an adapter forwards its external system's response under an id that system attached, one that originated as a `correlationId` carried out to it
- **THEN** the adapter propagates the id unchanged and equality routing appends the response to that open conversation, with no new addressing mode and no manager-side parsing

#### Scenario: The grouping decision is never the manager's

- **WHEN** any signal is posted
- **THEN** its id was supplied sender-side — minted from the sender's own aggregation or propagated verbatim from a round trip — and the manager only compares it for equality

### Requirement: Normalized signals enter through one inbound endpoint
The manager SHALL expose `POST /signal/inbound` (non-leader-gated) accepting `{source, signals: [{initiationId, conversationId?, signalId?, labels, title?, payload?, kind?, severity?}]}` where `kind` is `alert` (default), `job`, `task`, or `chat`.

`initiationId` is the sender-minted correlation id and is REQUIRED on every signal. "These N signals are one problem" is decided wherever the id was minted, the sender or its adapter, never by the manager.

`severity` is OPTIONAL. When present, it SHALL be one of exactly `critical`, `error`, `warning`, or `info`, the vocabulary `signal-severity` owns. Absent SHALL mean unrated, the only state a signal carried before this field existed.

A signal carrying any other value SHALL be refused with `400` naming the four accepted values. Validation SHALL run before anything is enqueued, so a refused signal creates nothing.

Accepting a signal SHALL mean durably ENQUEUEING it for the `in.signal` consumer, which stores it as a `Signal` (`signal-persistence`), never routing it. The consumer makes no routing decision.

The manager's signal routing, which reads each `Signal` after the consumer stores it, routes it afterwards by pure id equality:

- an addressed `chat` signal, one carrying `conversationId` as `A reply is a chat signal that addresses its conversation by id` states, is appended to that conversation after validation, whichever Pipeline or Coordinator opened it
- any other (unaddressed) signal whose `initiationId` equals an OPEN conversation's `correlationId`, originated by the claiming pipeline, is appended as a recurrence
- otherwise a new conversation is created, adopting the `initiationId` as its `correlationId`

The manager hosts no signal transports of its own. Every signal reaches it through this endpoint, which SHALL be the ONLY way work originates from outside a chat surface, and the only way a person's reply reaches a conversation.

`kind: job` SHALL route as a job-lane input (task-style prompt) with recurrence-on-session, so later ticks resume the agent.

`kind: task` SHALL route as a task-lane input with NO recurrence-on-session, so each posted task is its own request rather than news about a standing one. Unlike `kind: chat` it SHALL NOT require a channel label, because replies reach the claiming Pipeline's channels.

`title` SHALL override the derived conversation title. Conversation binding requires the source's Ready `Pipeline` claim (the pipeline's channels + profile). A signal for an unwired source is accepted, then stored and dropped, its explicit reason recorded on its `Signal`, never on the response, unless it is an addressed reply, which needs no claim. Payloads SHALL be stored out-of-line (`ConversationInput`).

Delivery is at-least-once.

- A re-send carrying the same `signalId` is deduplicated at storage.
- A re-send without one is stored as a further `Signal`. The consumer makes it safe: a repeat inside the source's cooldown window is dropped, and one outside it is appended to the open conversation by equality reuse. A reply is never subject to the window.

#### Scenario: Claimed source fans out per its pipeline
- **WHEN** an adapter posts a signal for a source claimed by a Ready Pipeline binding two channels
- **THEN** the resulting conversation carries thread bindings for both pipeline channels and uses the pipeline's profile

#### Scenario: Unwired source drops with a reason
- **WHEN** an adapter posts a signal for a source no Ready Pipeline claims
- **THEN** the response reports it queued with no routing reason, no conversation is created, and its `Signal` records `Dropped` with reason `unclaimed`

#### Scenario: A repeated id lands on its open conversation
- **WHEN** a signal arrives whose `initiationId` equals an open conversation's `correlationId` for the claiming pipeline, outside the source's cooldown
- **THEN** the signal is appended to that conversation as a recurrence, and no new conversation is created

#### Scenario: A fresh id opens a fresh conversation
- **WHEN** a signal arrives whose `initiationId` matches no open conversation for the claiming pipeline
- **THEN** a new conversation is created with `correlationId` set to that id

#### Scenario: Distinct ids never merge
- **WHEN** two signals with different `initiationId` values arrive on one source while both conversations are open
- **THEN** each routes to its own conversation, and neither is appended to the other's

#### Scenario: Job-kind signal takes the task lane
- **WHEN** an adapter posts a signal with `kind: job`
- **THEN** the resulting input dispatches with the task/job prompt template, not the read-only investigation template

#### Scenario: Task-kind signal opens its own conversation
- **WHEN** two `kind: task` signals with different `initiationId` values are posted to one source
- **THEN** two conversations are created, each with a task-lane input, and the second does not resume the first

#### Scenario: A task needs no chat surface
- **WHEN** a `kind: task` signal is posted carrying no `agentops.dev/channel` label
- **THEN** it is accepted, and the conversation binds the claiming Pipeline's channels

#### Scenario: Unknown source rejected
- **WHEN** `/signal/inbound` names a SignalSource that does not exist
- **THEN** the manager responds 404 and enqueues nothing

#### Scenario: An unknown severity value is refused
- **WHEN** a signal is posted with `severity: fatal`
- **THEN** the manager responds 400 naming `critical`, `error`, `warning`, and `info`, and no task, `Signal`, conversation or input is created

#### Scenario: A valid severity is accepted
- **WHEN** a signal is posted with `severity: critical`
- **THEN** the manager accepts it and routes it exactly as a signal with no severity would route

#### Scenario: A reply is not a recurrence of the claiming pipeline
- **WHEN** a chat reply addresses an open conversation that a different Pipeline opened
- **THEN** it is appended to that conversation and no conversation is created for the claiming Pipeline

### Requirement: Programmatic origination has no endpoint of its own
The manager SHALL expose no HTTP route that creates a Conversation from a directly named `Pipeline`. A caller that wants to start work SHALL post a signal to a `SignalSource` a Ready Pipeline claims, so that which agent answers, on which channels, with which capabilities is decided by declared wiring rather than chosen by the caller.

#### Scenario: The task endpoint is gone
- **WHEN** a client posts to the removed `/task` with any body
- **THEN** the manager responds 404 — the route does not exist, and no compatibility shim answers it

#### Scenario: A caller cannot pick a pipeline
- **WHEN** a caller wants a specific Pipeline to answer
- **THEN** it posts to a source that Pipeline claims; naming the Pipeline itself is not an available addressing form

### Requirement: Adapters need no Kubernetes access
The contract SHALL carry everything a signal adapter needs: `GET /signal/sources?adapter=<t>` returns that type's sources with opaque `spec.config` and a `credentialEnvPrefix` locating projected credentials (Secret key `K` at env `<prefix>K`). `GET/PUT /signal/state/{source}/{key}` persists cursor state (manager-side, as SignalSource annotations) across restarts.

`POST /signal/sources/{name}/status` sets the source's Ready condition. `GET /signal/threads` resolves a thread a surface holds to its conversation's ids, so a surface that carries replies needs no read of any conversation record.

The prefix SHALL derive from projection metadata only, never Secret values or key enumeration.

#### Scenario: Adapter reads its sources through the contract
- **WHEN** an adapter lists `GET /signal/sources?adapter=cron`
- **THEN** it receives each `adapter: cron` source's name, raw config, and credential prefix without Kubernetes API access

#### Scenario: Cursor survives adapter restart
- **WHEN** an adapter PUTs state key `last-fire` and later restarts and GETs it
- **THEN** the previously written value is returned

#### Scenario: Invalid config surfaces on the source
- **WHEN** an adapter reports `ready: false` with a reason for a misconfigured source
- **THEN** the SignalSource's status carries a False Ready condition with that reason

#### Scenario: A reply surface resolves a thread without a state read
- **WHEN** a signal adapter that carries replies needs a thread's correlation id
- **THEN** it reads it through `/signal/threads` and holds no state-read access

### Requirement: Signal endpoints authenticated with type-scoped derived tokens
Signal endpoints SHALL authenticate with the master adapter token or a per-`SignalAdapter` derived token (distinct derivation context from channel adapters, so same-named adapters on the two surfaces never share a token), scoped to that adapter's NAME. Listing SHALL be requested as `GET /signal/sources?adapter=<name>` — the parameter names the adapter, matching `SignalSource.spec.adapter`, and the retired `?type=` SHALL fail with 400 naming the replacement instead of returning an empty list. A token scoped to one adapter SHALL receive 403 when addressing another adapter's sources.

#### Scenario: Cross-surface token refused
- **WHEN** a ChannelAdapter's derived token calls any `/signal/*` endpoint
- **THEN** the manager responds 401 (the token validates against no SignalAdapter)

#### Scenario: Validation survives manager restart
- **WHEN** the manager restarts and an adapter re-uses its previously issued token
- **THEN** the token validates by re-derivation with no stored state

#### Scenario: Own sources listed, others refused
- **WHEN** an adapter authenticates with its derived token and requests `/signal/sources?adapter=<its own name>`
- **THEN** the request succeeds, while the same token addressing another adapter's name is refused with 403

#### Scenario: Retired parameter fails loudly
- **WHEN** an adapter built against the old contract requests `/signal/sources?type=cron`
- **THEN** the manager responds 400 naming `adapter` as the expected parameter

### Requirement: The specification is a versioned reference page

The signal adapter specification SHALL live at `docs/contracts/signal-adapter.md`
as a published reference page (front matter, permalink, a Specifications
nav entry). The page is moved there by
`runtime-specification`, and this change makes it a versioned specification.

The same change SHALL verify that `.claude/rules/documentation.md`'s routing
table has a row naming this page (the existing "Runtime/channel/signal
contract" row, `docs/contracts/<contract>.md`, does) and point
`docs/contracts.md` at it.

It SHALL carry a semver version, starting at `1.0.0`, and its own changelog
recording every version with what changed in it.

It SHALL state the manager's provisions and the adapter's obligations as two
named sections, each exhaustive for its party.

The manager's provisions SHALL include at least:

| Provision | Content |
|---|---|
| one inbound endpoint | `POST /signal/inbound` accepts every normalized signal, and it is the only way work originates from outside a chat surface |
| type-scoped derived-token auth | the master adapter token or a per-`SignalAdapter` derived token scoped to the adapter's name, with a derivation context distinct from channel adapters |
| id-equality routing and cooldown | an open conversation whose `correlationId` equals the signal's `initiationId` for the claiming pipeline receives a recurrence, else a new conversation adopts the id — and cooldown keys on `initiationId`, both manager-side |
| no Kubernetes access required | source listing, cursor state and status reporting reach the adapter through the contract's own endpoints |

The adapter's obligations SHALL include at least: normalize its transport into
signals and push them, mint `initiationId` where its aggregation already
happens and mint it deterministically so at-least-once re-sends repeat the
same id, and never emit a signal about agent-ops' own machinery, per the
self-exclusion invariant.

#### Scenario: An adapter author needs the contract

- **WHEN** an author sets out to build a signal adapter
- **THEN** `docs/contracts/signal-adapter.md` states every obligation of both
  parties
- **AND** the author needs no shipped adapter's source to build against it

#### Scenario: A normative statement changes

- **WHEN** a normative statement in the specification is added, changed or
  removed
- **THEN** the version moves as the compatibility rules direct, and the
  changelog records the change under the new version

### Requirement: Request and response field tables are hand-written

The specification's field tables — the inbound signal payload, the envelope
(`source`, `signals`), the source listing entry and the state/status bodies —
SHALL be hand-written, requirement-ID style, in the shape
`docs/contracts/runtime.md` uses.

`runtime-specification` added a `struct-table` marker to `docs-generate.py`
and removed it in the same change: the Go doc comments it copied verbatim
carried rationale normal for Go source but unreadable in a spec table. No
generator targets this page, so `docs-generate.py --check` SHALL stay clean
without regenerating any block here.

The source of truth for every field named stays `NormalizedSignal` in
`platform/manager/internal/httpapi/signals.go` — a reviewer traces each row to
it by reading the source, not by running a generator.

Dropping generated regeneration leaves no CI check of its own over this
drift.

The compensating control is the "A spec change carries conformance"
governance rule. A specification change is not archivable until every
shipped adapter's own conformance suite passes against it, so a table a
reviewer missed by hand still fails there before the change lands.

#### Scenario: A field is added in code only

- **WHEN** a json-tagged field is added to the normalized signal struct
- **THEN** the specification's table is edited by hand to match, and the
  change is incomplete until it does

#### Scenario: Someone looks for a generated block here

- **WHEN** someone runs `docs-generate.py --check` expecting it to touch this
  page
- **THEN** it reports nothing to regenerate, because no marker names this
  page's tables

### Requirement: Compatibility rules make additive change safe

This is the COMPAT statement "A missing correlation id is rejected, never
synthesized" promises above: there is no compatibility shim for a missing
`initiationId`.

A `1.x` adapter, or any signal with no `initiationId`, gets the same `4xx`
naming the field, never a manager-synthesized id, matching
`docs/contracts/signal-adapter.md`'s own `COMPAT-1`.

The manager MUST ignore inbound payload fields it does not know. This codifies
the decoding behavior already shipped, and it makes an additive field a MINOR
change.

| Version part | Moves when |
|---|---|
| MAJOR | an adapter conformant with the previous version stops conforming |
| MINOR | a new optional capability or field is added |
| PATCH | a clarification that changes no obligation |

Section anchors SHALL be stable names. The guide and the shipped adapter pages
link by anchor, so renaming a published anchor is a breaking change to the
document and moves MAJOR.

#### Scenario: An unknown field arrives

- **WHEN** an inbound payload carries a field the manager does not know
- **THEN** the manager ignores it and the post proceeds, so the change that
  added the field was MINOR

#### Scenario: A published anchor is renamed

- **WHEN** a change renames a section anchor the guide or a shipped adapter
  page links
- **THEN** the change is MAJOR, because a conformant reader's reference
  stopped resolving

### Requirement: Conformance is a minimal/optional split

The specification SHALL end with a Conformance section stating that an
adapter implementing every requirement on the page except its Optional
capabilities is fully conformant. This matches `docs/contracts/runtime.md`'s
own shape, not a per-requirement test registry.

A capability is Optional only by being a row of the page's `Optional
capabilities` table, each naming its trigger. Every other requirement is
mandatory.

Judging a shipped adapter conformant SHALL mean reading that adapter's own
tests against every requirement on the page, including the conformance suite
in `platform/manager/test/conformance/` (which runs every shipped signal
adapter's built binary against a fake manager), and fixing any gap before its
claimed version moves.

#### Scenario: An adapter is judged conformant

- **WHEN** someone claims a signal adapter conforms to a specification
  version
- **THEN** every requirement on the page except Optional capabilities holds
  for that adapter, verified by reading its own tests

#### Scenario: An optional capability is missing

- **WHEN** a shipped adapter implements none of the Optional capabilities
- **THEN** it stays fully conformant, because none is required

### Requirement: The adopter guide is the station procedure

`docs/guides/signal-adapter.md` SHALL be the exact ordered procedure for
introducing a signal adapter. Each step SHALL cite the specification section it
implements by anchor, and each SHALL end in a verification.

References SHALL run one direction. The guide cites the specification, and the
specification never depends on the guide. The guide SHALL state no requirement
of its own.

#### Scenario: A step is followed

- **WHEN** a reader completes a step of the guide
- **THEN** the step's verification tells them it worked before the next step
  begins
- **AND** the cited anchor names where the obligation is normative

#### Scenario: The guide and the specification disagree

- **WHEN** a statement in the guide contradicts the specification
- **THEN** the specification wins and the guide is the defect, because the
  guide states no requirement of its own

### Requirement: Shipped signal adapters claim a specification version

Each shipped signal adapter's documentation page SHALL state the specification
version that adapter conforms to.

| Adapter | Claim lives on |
|---|---|
| `signals/alertmanager` | `docs/integrations/prometheus.md` |
| `signals/k8s-events` | `docs/integrations/kubernetes.md` |
| `signals/ha` | `docs/integrations/home-assistant.md` |
| `signals/pulse` | `docs/integrations/pulse.md` |
| `signals/telegram` | `docs/integrations/telegram.md` |
| `signals/cron` | `docs/guides/signal-adapter.md` — it has no page of its own |

#### Scenario: An adopter checks a shipped adapter

- **WHEN** an adopter opens a shipped signal adapter's page
- **THEN** it names the specification version the adapter conforms to
- **AND** that version exists in the specification's changelog

#### Scenario: An adapter with no page of its own

- **WHEN** an adopter looks for `signals/cron`'s conformance claim
- **THEN** the guide carries it, because the guide is the page that owns cron

### Requirement: A specification change carries conformance

A change that moves the MAJOR or MINOR version of
`docs/contracts/signal-adapter.md` MUST, in the same change, bring every
shipped signal adapter — `signals/cron`, `signals/alertmanager`,
`signals/k8s-events`, `signals/ha`, `signals/pulse`, `signals/telegram` —
into conformance with the new version.

The same change MUST move the version every shipped adapter page claims. The
change is not finished while any shipped adapter conforms only to the previous
version, so the specification never runs ahead of what ships.

A PATCH-only change alters no obligation, so it is exempt from the adapter walk
and the claimed versions stay as they are.

The first version, `1.0.0`, documented shipped behavior and walked that
checklist for the five adapters that shipped then. `signals/pulse` joined the
enumeration at `2.2.0` — a shipped adapter a list omits is exempt from
nothing, so the omission was the defect, never an exemption.

#### Scenario: The specification version moves

- **WHEN** a change bumps the specification's MAJOR or MINOR version
- **THEN** the same change updates every shipped signal adapter and every
  claimed version, or the change is not archivable

#### Scenario: A PATCH clarification

- **WHEN** a change moves only the PATCH version
- **THEN** no adapter or claimed version needs to change

### Requirement: The specification governs the agent's own changes

The existing scoped rule `.claude/rules/signal-rules.md` SHALL be extended, not
duplicated in a new file. It already loads for `signals/**` and
`internal/ingest/`, and SHALL also load for the signal endpoints in
`internal/httpapi/`.

The rule SHALL state that a change there is verified against the specification
before it is claimed done. It SHALL state that the specification itself is
NEVER edited without the user's explicit approval.

#### Scenario: A governed surface changes

- **WHEN** an agent session changes a signal adapter or the manager's ingest
  surface
- **THEN** the loaded rule directs it to verify the change against
  `docs/contracts/signal-adapter.md` before claiming the work done

#### Scenario: A session reaches for the specification itself

- **WHEN** an agent session would edit `docs/contracts/signal-adapter.md`
  without the user's explicit approval
- **THEN** the rule directs it to stop and ask, and the session reports the
  conflict instead of editing

### Requirement: A post-emit refractory window is the one named allowance in the no-dedup rule

An adapter MUST NOT implement dedup, cooldown or recurrence. The
manager's cooldown on `initiationId` is the one dedup authority.

The specification SHALL name ONE carve-out beside that obligation — the
post-emit refractory window. It bounds an adapter's own re-post chatter, and
decides nothing about recurrence.

| Bound | Rule |
|---|---|
| post-emit only | the window opens only when the adapter itself emitted a signal — a condition never reported is never suppressed |
| one id | it suppresses only re-posts carrying the emitted signal's own `initiationId`, never collapsing distinct ids |
| length | no longer than the emitting rule's own dwell, with a floor of one minute |
| no substitute | the manager's cooldown stays the dedup authority — the window only saves round trips cooldown would have absorbed |
| declared | an adapter relying on the window SHALL declare it, with its length, in that adapter's own capability spec |

Naming the allowance is an additive change. The specification version SHALL
move to `2.2.0`, and its changelog SHALL record the allowance under that
version.

#### Scenario: A suppressed re-post changes nothing the manager would have kept

- **WHEN** an adapter emitted a signal and the same condition recurs within the declared window
- **THEN** no re-post is made, and the conversation's state equals what the manager's cooldown would have produced for that re-post

#### Scenario: Distinct ids are never collapsed by the window

- **WHEN** a different condition with its own `initiationId` arises while another id's window is open
- **THEN** its signal is posted normally

#### Scenario: Recurrence past the window repeats the id

- **WHEN** the emitted condition still recurs after the window closes
- **THEN** the adapter re-posts under the same `initiationId` and the manager routes it as a recurrence

#### Scenario: An undeclared suppression is a conformance gap

- **WHEN** an adapter suppresses its own post-emit re-posts and its capability spec declares no window
- **THEN** the adapter is judged against the no-dedup obligation as written, and the suppression is a conformance gap

### Requirement: The inbound response acknowledges storage, never routing

`POST /signal/inbound`'s success response SHALL report what the manager
ACCEPTED, and nothing it decided later:

| Status | Body |
|---|---|
| `202` | `{"invocationId": "<id>", "taskIds": ["<id>"], "queued": <n>, "reason": "<optional>"}` |
| `400` | `{"error": "<message>"}` — a signal was refused before enqueueing (for example an unknown `severity`), nothing is created |
| `404` | `{"error": "<message>"}` — the named SignalSource does not exist, nothing is enqueued |
| `5xx` | `{"error": "<message>"}` — a signal could not be enqueued, so the batch is not acknowledged |

```json
{
  "invocationId": "inv-4c2a",
  "taskIds": ["tsk-91e0", "tsk-91e1"],
  "queued": 2
}
```

After a `5xx` the adapter re-sends the batch. Any signal that did land is deduplicated by its `signalId`.

- `queued` counts the batch's signals accepted: each has one durably
  enqueued `ingest-signal` task. It does not say a `Signal` exists yet.
  Every admitted signal counts, whatever later processing or routing
  decides.
- `taskIds` lists one task id per accepted signal, in the order posted.
  `invocationId` names the request. An adapter MAY ignore both.
- `reason` is present only when the source's `attributeFilters` refused
  part of the batch — the one decision made before enqueueing.
- `conversations` SHALL NOT be returned. No conversation exists when the
  response is written.
- No routing outcome SHALL appear on the response — unclaimed, ambiguous,
  cooldown, capacity. Each is recorded on the signal's `Signal`, and a chat
  surface is told from there.
- An adapter SHALL treat any `2xx` as accepted, never `200` alone.

A `5xx` asks for the adapter's ordinary at-least-once re-send, with the same
`initiationId` and the same `signalId` where one was sent. A signal with a
`signalId` is deduplicated at creation. One without is stored as a new
signal, and the consumer's cooldown and equality reuse resolve it.

The success status moves from `200` to `202`, and `queued` moves from
"stored" to "accepted". The two new fields are additive:

- no shipped adapter's obligation reads the status value, `conversations` or
  a routing `reason`, and none checks for an exact `200` (verified over
  `signals/*`), so none stops conforming — by the page's own rule that
  is not MAJOR
- the new status, fields and the any-`2xx` rule are the added parts, so the
  version SHALL move to `2.4.0` (MINOR), its changelog recording the status
  change
- every shipped adapter's claimed version moves to `2.4.0` in the same
  change, per "Shipped signal adapters claim a specification version"
- the conformance walk is owed all the same, per "A specification change
  carries conformance"

#### Scenario: The response counts stored signals

- **WHEN** an adapter posts two signals to an unwired source
- **THEN** the response is `202` with `queued: 2`, two `taskIds`, no
  `conversations` and no `reason`

#### Scenario: An enqueue failure is not acknowledged

- **WHEN** the manager cannot enqueue a signal of the batch
- **THEN** the response is `5xx` with an `error`, and a re-send of the
  batch is accepted: signals with a `signalId` that already landed are
  deduplicated, the rest are enqueued and any duplicate is resolved at
  consumption by cooldown or equality reuse

#### Scenario: A filtered part of the batch is reported

- **WHEN** one of two posted signals fails the source's `attributeFilters`
- **THEN** the response reports `queued: 1`, one task id and the filtered
  `reason`

#### Scenario: One invalid signal refuses the whole batch

- **WHEN** a batch posts one signal with `severity: fatal` and two valid signals
- **THEN** the response is `400` and no task is enqueued for any of the three

#### Scenario: An adapter that checks only for success keeps working

- **WHEN** an adapter that treats any `2xx` as delivered posts a batch
- **THEN** the `202` reply counts as delivered and the adapter changes nothing

#### Scenario: The contract records the replacement

- **WHEN** a reader opens the published specification
- **THEN** its version is `2.4.0`, and the changelog records the `200` to
  `202` move and the two added fields

### Requirement: A signal may carry a per-message id

A normalized signal MAY carry `signalId`, OPTIONAL. The manager SHALL accept its absence:

| Field | Type | Required | Description |
|---|---|---|---|
| `signalId` | string | no | The sender's id for this one MESSAGE, stable across every re-send of it. 1 to 256 bytes, printable ASCII without spaces. Not the `initiationId`, which correlates many messages on purpose. |

- Present: the manager SHALL deduplicate a re-send of the message, per
  `(source, signalId)`, for as long as its stored `Signal` exists — through
  every phase, until the manager's TTL deletes it. Duplicates are
  acknowledged and counted in `queued`.
- Absent: today's behaviour. A re-send is stored again and the manager's
  cooldown and equality reuse resolve it.
- Invalid: the WHOLE batch is refused with `400` naming `signalId`.
- Unknown to an older manager: ignored, per `COMPAT-2` of `docs/contracts/signal-adapter.md`.

The field is additive, so by the page's own rule the change is MINOR. A
conformant `2.2.0` adapter that sends none stays conformant, which is why the
version is `2.3.0` and not MAJOR.

#### Scenario: A message re-sent after a 5xx is stored once

- **WHEN** an adapter's post is answered `5xx` after some signals landed, and
  it re-sends the batch with the same `signalId`s
- **THEN** the signals that landed are not stored again, and the rest are stored

#### Scenario: A signal without signalId still posts

- **WHEN** an adapter that sends no `signalId` posts a signal
- **THEN** it is accepted exactly as before

### Requirement: Every shipped signal adapter sends a stable signalId

Each shipped signal adapter — `signals/cron`, `signals/alertmanager`,
`signals/k8s-events`, `signals/ha`, `signals/pulse`, `signals/telegram` —
SHALL send a `signalId` on every signal.

The id SHALL be stable across a re-send of the same delivery, including the
re-send after a `5xx` or a transport error. It SHALL differ between two
messages the sender regards as distinct.

Each adapter's own specification states what a message is for that adapter.
The specification SHALL add `signalId` to the adapter's obligations, and its
changelog SHALL record it under `2.3.0`.

The conformance suite (`platform/manager/test/conformance/`) SHALL check that
each shipped adapter:

- sends a non-empty `signalId` within the bound on every post
- re-sends the SAME `signalId` after the fake manager answers `5xx`
- sends a different `signalId` for a different message

#### Scenario: Conformance checks the re-send

- **WHEN** the conformance suite makes the fake manager answer `5xx` to an
  adapter's first post
- **THEN** the adapter's retry carries the same `signalId` as the first post

#### Scenario: A shipped adapter without a signalId fails

- **WHEN** a shipped adapter posts a signal with no `signalId`
- **THEN** its conformance case fails

### Requirement: A reply is a chat signal that addresses its conversation by id

A person's reply in a thread the manager bound SHALL reach the manager as a `chat` signal on `POST /signal/inbound`, and by no other route. The signal SHALL carry:

| Field | Value |
|---|---|
| `kind` | `chat` |
| `initiationId` | the `correlationId` of the conversation, propagated verbatim |
| `conversationId` | the conversation's `ID`, its unique system identity and never its `Name` |
| `labels["agentops.dev/channel"]` | the `Channel` the thread belongs to |
| `signalId` | the delivery's own id, different for every message |

A reply carries BOTH ids. The `initiationId` is the conversation's `correlationId`, unchanged from `ADP-2` of `docs/contracts/signal-adapter.md`. The `conversationId` field ADDRESSES the conversation. It is a first-class field of the signal and not a label, because a label is metadata and the address is part of the signal's meaning.

A signal whose `conversationId` is absent or null is UNADDRESSED. Every initial signal, a new request or any other kind, is unaddressed and routes exactly as today.

Addressing is a plain lookup by ID, as `/<pipeline> <task>` addressing is a plain `Get` with no claim check and no Ready check. A claim (`signalSourceRefs`) only decides who answers UNADDRESSED input. So no claiming Pipeline check, no `pipelineRef` check and no disambiguation among conversations that share a `correlationId` applies.

`MGR-2` of that page is UNCHANGED for unaddressed signals. An addressed signal bypasses it exactly as addressing already does.

A reply SHALL be appended to the conversation it addresses as an input once the validation below passes.

#### Scenario: A reply reaches a conversation another source opened

- **WHEN** an alert source opened a conversation bound to the `home-ops` channel and a person replies in its thread, producing a chat signal that carries its `correlationId` as `initiationId`, its `ID` as `conversationId` and the channel label `home-ops`
- **THEN** the reply is appended to that conversation as an input, though the chat source is claimed by no Pipeline that opened it

#### Scenario: A reply needs no claim

- **WHEN** a reply is posted to a chat source no Ready Pipeline claims
- **THEN** it is still appended to the conversation it addresses, and no `unclaimed` drop is recorded

#### Scenario: The identity tells conversations of one correlation id apart

- **WHEN** two conversations share one `correlationId` and a reply carries the `conversationId` of the older one
- **THEN** the reply addresses the older conversation and is never appended to the newer one

#### Scenario: A chat signal without the field is a new request

- **WHEN** a chat signal carries no `conversationId`
- **THEN** it is routed as a new request under `chat-signal-origination` and `MGR-2` of `docs/contracts/signal-adapter.md`, even when its `initiationId` equals a conversation's `correlationId`

### Requirement: The `conversationId` field has a schema, a kind rule and a compatibility line

`conversationId` SHALL be an OPTIONAL field of a normalized signal. Absent and `null` SHALL both mean unaddressed. A value that is not a string, or is an empty string, SHALL refuse the WHOLE batch with `400` naming `conversationId`, before anything is enqueued.

The field SHALL be accepted on a `chat` signal only. On any other `kind` the batch SHALL be refused with `400` naming `conversationId`. That is the smaller surface, and it exposes an adapter's mistake at once where silent ignoring would hide it.

```
{"source": "telegram", "signals": [{
  "kind": "chat",
  "initiationId": "alert-node-down",
  "conversationId": "c0ffee00-1111-2222-3333-444455556666",
  "signalId": "tg-4711-9",
  "labels": {"agentops.dev/channel": "home-ops"},
  "payload": "restart it"
}]}
```

`agentops.dev/channel` stays a LABEL and stays REQUIRED on a chat signal (`LANE-2` of `docs/contracts/signal-adapter.md`).

COMPAT: a manager older than `2.7.0` ignores the unknown field (`COMPAT-2` of `docs/contracts/signal-adapter.md`) and would treat the reply as a NEW REQUEST. A signal adapter that sends replies SHALL NOT send one to such a manager.

Every response on `/signal/*` SHALL carry the header `X-Agentops-Signal-Contract`, naming the contract version the manager implements.

- An adapter SHALL send a reply only after it has seen the header at `2.7.0` or later.
- A response without the header comes from an older manager.
- The changelog and the migration steps SHALL state this.

#### Scenario: A response names the contract version

- **WHEN** an adapter posts to `/signal/inbound` or reads `/signal/threads`
- **THEN** the response carries `X-Agentops-Signal-Contract` with the manager's signal contract version

#### Scenario: An older manager sends no header

- **WHEN** an adapter receives a `/signal/*` response with no `X-Agentops-Signal-Contract` header
- **THEN** it treats the manager as older than `2.7.0` and posts no reply to it

#### Scenario: A non-string value is refused

- **WHEN** a chat signal carries `conversationId: 42`
- **THEN** the manager responds 400 naming `conversationId` and enqueues nothing from the batch

#### Scenario: An empty string is refused

- **WHEN** a chat signal carries `conversationId: ""`
- **THEN** the manager responds 400 naming `conversationId`

#### Scenario: Null is unaddressed

- **WHEN** a chat signal carries `conversationId: null`
- **THEN** it is accepted and routes as an unaddressed signal

#### Scenario: Another kind refuses the field

- **WHEN** an `alert` signal carries a `conversationId`
- **THEN** the manager responds 400 naming `conversationId`

### Requirement: The manager validates a reply in a fixed order and names the refusal

The manager SHALL validate a reply in this order. The first failing step drops the signal with its reason recorded on its `Signal`. No input SHALL be appended and no conversation SHALL be created.

| Step | Check | Reason on failure |
|---|---|---|
| 1 | a conversation with that `conversationId` exists | `conversation_unknown` |
| 2 | its `correlationId` equals the signal's `initiationId` | `correlation_mismatch` |
| 3 | the conversation is not `Closed` | `conversation_closed` |
| 4 | the conversation holds a binding on the channel the `agentops.dev/channel` label names | `channel_not_bound` |

The binding is membership and authorisation proof and drives echo exclusion. It SHALL NOT be used to find the conversation.

#### Scenario: An unknown id is dropped

- **WHEN** a reply carries a `conversationId` no conversation holds
- **THEN** it is dropped as `conversation_unknown` and no conversation is created

#### Scenario: A mismatched correlation id is dropped

- **WHEN** a reply's `initiationId` differs from the addressed conversation's `correlationId`
- **THEN** it is dropped as `correlation_mismatch` and no input is appended

### Requirement: A reply is never suppressed by cooldown

The manager SHALL NOT apply a source's cooldown to a signal it recognizes as a reply. A reply SHALL NOT open a cooldown window, and a window an earlier signal opened SHALL NOT drop a reply.

Two replies in one thread share an `initiationId` by design. They are told apart by their `signalId`. A source's cooldown continues to apply to every other signal exactly as before, including a chat origination.

#### Scenario: A second reply is delivered

- **WHEN** a person sends two replies in one thread on a chat source whose `cooldownHours` is 6
- **THEN** both are appended to the conversation and neither is dropped as a repeat

#### Scenario: A reply does not start a window

- **WHEN** a reply is appended
- **THEN** no cooldown window for its `initiationId` is opened by it

#### Scenario: An origination is still bound by cooldown

- **WHEN** two chat originations on a source with a non-zero cooldown carry the same `initiationId`
- **THEN** the second is dropped by cooldown as before

### Requirement: A reply is delivered to every bound channel except the one it came from

The `agentops.dev/channel` label SHALL name the surface a reply entered on, and that name SHALL drive echo exclusion. The manager SHALL deliver the reply to every bound channel except the named one, unless the named channel's adapter declares `echoesOwnMessages: false`. The decision is per destination.

A label naming a channel the addressed conversation holds no thread binding on SHALL be dropped with reason `channel_not_bound`, no input SHALL be appended, and the reason SHALL be recorded on its `Signal`.

#### Scenario: The origin surface does not get its own message back

- **WHEN** a reply labelled `home-ops` arrives for a conversation bound to `home-ops` and `console`
- **THEN** `console` receives it as a `relay` message and `home-ops` does not

#### Scenario: A surface without a transport echo gets its message back

- **WHEN** a reply labelled `console` arrives and the console adapter declares `echoesOwnMessages: false`
- **THEN** the console receives its own user's message and renders it

#### Scenario: A label naming an unbound channel is dropped

- **WHEN** a reply's label names a channel the conversation holds no thread on
- **THEN** the signal is dropped with reason `channel_not_bound` and the conversation receives no input

### Requirement: The busy-ack and the loop guard keep their meaning on the signal lane

A reply that arrives while the conversation has a unit in flight SHALL be queued serially behind it, and the manager SHALL emit a busy-ack to every bound channel as it does for any input.

The manager SHALL refuse a reply whose origin surface is its own target conversation, the shape a self-feeding loop takes. The signal SHALL be dropped with reason `self_input` and no input SHALL be appended.

A signal adapter SHALL NOT post, as a chat signal, anything it received as an operation. It SHALL NOT re-ingest its own outbound posts.

#### Scenario: A reply to a busy conversation is queued and acknowledged

- **WHEN** a reply arrives while a unit is in flight
- **THEN** it is appended behind that unit and a busy-ack operation is emitted

#### Scenario: A self-input is refused

- **WHEN** a reply's origin surface is the conversation it targets
- **THEN** the signal is dropped with reason `self_input` and no input is appended

### Requirement: A reply for a closed conversation is refused, not rerouted

A reply that addresses a `Closed` conversation by its `conversationId` SHALL NOT open a conversation and SHALL NOT be routed to another one that shares its `correlationId`.

The signal SHALL be dropped with reason `conversation_closed`, it SHALL append no input, and the labelled surface SHALL be told as `conversation-close` states.

#### Scenario: A reply to a closed conversation opens nothing

- **WHEN** a reply arrives for a conversation in phase `Closed`
- **THEN** no conversation is created, no input is appended, and the `Signal` records `conversation_closed`

### Requirement: A signal adapter resolves a thread to its correlation id through the contract

The manager SHALL serve `GET /signal/threads?channel=<name>&threadId=<id>` to the master adapter token and to a derived signal-adapter token. A found thread SHALL answer `200` with the conversation's `conversationId` and `correlationId`, and nothing else. An adapter needs BOTH to post a reply.

A caller that already reads the conversation through its state access, as the console does, needs no lookup.

```
GET /signal/threads?channel=home-ops&threadId=4711
200
{"conversationId": "c0ffee00-1111-2222-3333-444455556666", "correlationId": "alert-node-down"}
```

| Status | Meaning |
|---|---|
| `404` | no conversation holds that thread on that channel, naming both |
| `409` | the conversation predates correlation ids, so a reply cannot be routed, naming that reason |
| `400` | a missing parameter, naming it |

A `Closed` conversation SHALL be answered normally. Refusing its reply is the manager's decision at the reply, not the lookup's. An adapter SHALL treat a `404` as a message to drop and SHALL NOT post a signal for it.

The route SHALL change nothing and SHALL be served by every replica.

#### Scenario: A thread resolves to its ids

- **WHEN** a signal adapter looks up a thread a conversation holds
- **THEN** it receives that conversation's `conversationId` and `correlationId` and no other field

#### Scenario: An unknown thread is not guessed

- **WHEN** a signal adapter looks up a thread no conversation holds
- **THEN** the manager responds 404 naming the channel and the thread, and the adapter posts no signal

#### Scenario: A conversation without a correlation id says why

- **WHEN** the lookup finds a conversation created before correlation ids existed
- **THEN** the manager responds 409 naming that reason

#### Scenario: A channel token does not open the lookup

- **WHEN** a derived channel-adapter token is presented on `/signal/threads`
- **THEN** the manager responds 401
