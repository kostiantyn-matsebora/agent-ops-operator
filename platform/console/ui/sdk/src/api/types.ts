// Wire types, mirroring the Go BFF exactly.
//
// Hand-written rather than generated: the BFF and the SPA ship in one image
// from one repo, so a mismatch is caught by the build that produces both — and
// a generator would be a second toolchain for a surface one person maintains.

export type Health = 'ok' | 'bad' | 'unknown' | 'none'

export interface Condition {
  type: string
  status: string
  reason?: string
  message?: string
  lastTransitionTime?: string
}

export interface ObjectMeta {
  name: string
  namespace?: string
  uid?: string
  resourceVersion?: string
  creationTimestamp?: string
  labels?: Record<string, string>
  annotations?: Record<string, string>
}

export interface K8sObject {
  kind: string
  metadata: ObjectMeta
  spec?: unknown
  status?: unknown
}

// ---- topology ----------------------------------------------------------------

export interface EdgeTraffic {
  events: number
  errors: number
  ratePerMin: number
  p50LatencyMs?: number
  maxLatencyMs?: number
  lastTs?: string
  /** Manager enqueued, no adapter confirmed — rendered distinctly from success. */
  unconfirmed?: boolean
}

/** A system outside the install an adapter CR declares it faces, verbatim. */
export interface ExternalRef {
  name: string
  /** sender (pushes to the adapter), api (called by it) or kubernetes. */
  kind: string
}

export interface GraphNode {
  id: string
  kind: string
  name: string
  health: Health
  reason?: string
  message?: string
  detached?: boolean
  active: number
  recent: number
  /** A pipeline's declared icon reference, verbatim, drawn in its mark. */
  icon?: string
  /** The chart bundle that installs the object, from its Helm label. */
  bundle?: string
  image?: string
  harness?: string
  vendor?: string
  externals?: ExternalRef[]
  servedBy?: string
  phase?: string
  runtimePod?: string
}

export type EdgeKind =
  | 'feeds' | 'answers' | 'posts' | 'served-by' | 'uses' | 'runs-on' | 'opened'
  | 'sends' | 'calls'
  // capability: a Pipeline or Coordinator naming an AgentCapability instead of
  // inlining it. escalates-to: a Coordinator's channelRefs, opened only on
  // escalation. invokes: a Coordinator's agents[] entry.
  | 'capability' | 'escalates-to' | 'invokes'

export interface GraphEdge {
  from: string
  to: string
  kind: EdgeKind
  dangling?: boolean
  traffic?: EdgeTraffic
}

/** One node of the Components view: a component the repository builds, or a system outside. */
export interface Component {
  /** `<role>/<name>`, which is `<activity node kind>/<name>` wherever a hop names one. */
  id: string
  role: string
  name: string
  image?: string
  /** Pods running it now. */
  count: number
  health: Health
  reason?: string
  message?: string
  bundle?: string
  /** The Model node ids this component carries. */
  implements?: string[]
  workload?: string
  servedBy?: string
  externalKind?: string
  harness?: string
  vendor?: string
  url?: string
}

export interface Container {
  name: string
  image?: string
  /** On a runtime pod: runtime-image, context-sync or egress-proxy. */
  role?: string
  ready: boolean
  restarts: number
}

/** One node of the Infrastructure view. */
export interface Pod {
  id: string
  name: string
  component?: string
  clusterNode?: string
  phase?: string
  health: Health
  reason?: string
  conversation?: string
  pipeline?: string
  containers: Container[]
}

/** One windowed hop aggregate, in the activity vocabulary. */
export interface EdgeStat {
  from: NodeRef
  to: NodeRef
  events: number
  errors: number
  ratePerMin: number
  p50LatencyMs?: number
  maxLatencyMs?: number
  lastTs?: string
  unconfirmed: boolean
}

export interface Topology {
  nodes: GraphNode[]
  edges: GraphEdge[]
  windowSeconds?: number
  eventNodeKinds: Record<string, string>
  components?: Component[]
  componentEdges?: GraphEdge[]
  pods?: Pod[]
  hops?: EdgeStat[]
}

export interface TopologyResponse {
  /** Modules this answer could not read because they are not composed. */
  unavailable?: string[]
  topology: Topology
  consoleChannel: string
  unjoinedPipelines: string[] | null
  synced: Record<string, boolean>
  stream: StreamHealth
  oldestEvent: string
  metricsAvailable: boolean
}

// ---- activity ----------------------------------------------------------------

export interface NodeRef {
  kind: string
  name: string
}

export interface ActivityEvent {
  cursor: string
  ts: string
  kind: string
  from?: NodeRef
  to?: NodeRef
  status: string
  conversation?: string
  pipeline?: string
  runId?: string
  opId?: string
  inputId?: string
  latencyMs?: number
  code?: string
  detail?: string
  adapter?: string
  /** Bounded facts with no durable home: tokens, a tool, a stop reason. Never content. */
  data?: Record<string, string>
}

export interface ActivityResponse {
  events: ActivityEvent[]
  cursor: string
  stream: StreamHealth
}

export interface StreamHealth {
  connected: boolean
  cursor?: string
  events: number
  resyncs: number
  error?: string
  /**
   * When history was last lost, and why. Present means the activity window is
   * NOT a continuous record.
   *
   * It arrives on the health rather than on the stream deliberately: a gap
   * outlives the connection that reported it, and the browser that matters is
   * usually the one opened AFTER something went wrong.
   */
  lastGap?: { ts: string; detail?: string }
}

// ---- trace --------------------------------------------------------------------
//
// `GET /channel/trace/stream` (docs/contracts/channel-adapter.md's `OPS-27`,
// `OPS-28`, `MGR-16`, `MGR-17`), relayed byte for byte, never persisted — a
// path of its own, never folded into `ActivityEvent` (runtime-trace design
// D1). Mirrors the manager's own `TraceEvent`
// (`platform/manager/internal/conversations/contract/work.go`) field for
// field; TypeScript has no separate "explicit null" from "absent", so Go's
// `omitempty` pointer `*bool` becomes a plain optional `boolean`.

export type TraceEventKind = 'thinking' | 'text' | 'tool.start' | 'tool.update' | 'tool.end'

export interface TraceEvent {
  convo: string
  runId: string
  /** Unique and increasing within the run — a jump greater than +1 is a gap the client detects itself, never a server signal (design D4). */
  seq: number
  kind: TraceEventKind
  text?: string
  toolCallId?: string
  tool?: string
  arguments?: string
  output?: string
  success?: boolean
  truncated?: boolean
}

// ---- overview ----------------------------------------------------------------

export interface WorkloadInfo {
  name: string
  image?: string
  digest?: string
  desired: number
  ready: number
  restarts: number
  problem?: string
}

export type ProblemSource = 'reported' | 'derived' | 'pod'

export interface Problem {
  kind: string
  name: string
  type: string
  reason?: string
  message?: string
  since?: string
  source: ProblemSource
}

export interface QueueStat {
  adapter: string
  queued: number
  claimed: number
  oldestQueuedOpId?: string
  oldestQueuedAgeSeconds?: number
  oldestClaimedOpId?: string
  oldestClaimedAgeSeconds?: number
}

export interface CooldownStat {
  source: string
  suppressed: number
  windowSeconds: number
}

export interface ManagerStatus {
  version?: string
  leader?: string
  now?: string
  runtimeSlots: { inUse: number; max: number; waiting: number }
  queues: QueueStat[] | null
  cooldowns: CooldownStat[] | null
  /** Present while context storage is treated as unavailable install-wide.
   * Work is HELD, not failed, and no runtime pods are provisioned. */
  storageOutage?: { since?: string; forSeconds: number }
}

export interface AdapterInfo {
  kind: string
  name: string
  image?: string
  servedBy?: string
  health: Health
  reason?: string
  serves: number
}

export interface Overview {
  /** Modules this answer could not read because they are not composed. */
  unavailable?: string[]
  namespace: string
  manager?: ManagerStatus
  managerError?: string
  stream: StreamHealth
  workloads: WorkloadInfo[]
  runtimes: { name: string; image?: string }[]
  adapters: AdapterInfo[]
  counts: Record<string, number>
  synced: Record<string, boolean>
  problems: Problem[] | null
}

// ---- queues ------------------------------------------------------------------

export type StuckReason =
  | 'nothing-claiming'
  | 'adapter-wedged'
  | 'at-runtime-ceiling'
  | 'runtime-hung'

export interface WorkRow {
  conversation: string
  title?: string
  pipeline?: string
  phase?: string
  queued: number
  ageSeconds: number
  inflight?: string
  inflightAgeSeconds?: number
  stuck?: StuckReason
}

export interface DeliveryRow {
  adapter: string
  queued: number
  claimed: number
  oldestQueuedOpId?: string
  oldestQueuedAgeSeconds?: number
  oldestQueuedConversation?: string
  oldestClaimedOpId?: string
  oldestClaimedAgeSeconds?: number
  oldestClaimedConversation?: string
  stuck?: StuckReason
  adapterHealth?: Health
}

/** One pool's slots: how many are in use, the ceiling, and how many wait behind it. */
export interface PoolStat {
  inUse: number
  max: number
  waiting: number
}

export interface Queues {
  /** The conversations pool — an uncaused conversation, no `spec.causedBy`. */
  capacity: PoolStat
  /** The members pool — a Coordinator member, `causedBy` set. Additive: absent
   * until the backend reports it, same shape as `capacity`. */
  members?: PoolStat
  work: WorkRow[]
  delivery: DeliveryRow[]
  cooldowns: CooldownStat[]
  error?: string
}

// ---- configuration -----------------------------------------------------------

export interface KindInfo {
  kind: string
  title: string
  count: number
  synced: boolean
}

export interface InventoryRow {
  name: string
  /** The object's own declared icon reference, verbatim, for any kind. */
  icon?: string
  uid?: string
  created?: string
  labels?: Record<string, string>
  annotations?: Record<string, string>
  health: Health
  conditions?: Condition[]
  summary?: string
  columns?: Record<string, string>
  findings: number
}

export interface Finding {
  kind: string
  name: string
  check: string
  reason: string
  message: string
  ref?: string
}

export interface InboundRef {
  kind: string
  name: string
  field: string
  /** The referencing object's own declared icon, verbatim — so a "used by" chip draws it with no second lookup. */
  icon?: string
}

export interface ResolvedCapabilities {
  pipeline: string
  profile: string
  runtime?: string
  allowedTools: string[]
  toolsMode: string
  toolsets: string[]
  mcpConfigs: string[]
  mcpServers: string[]
  unresolved?: string[]
}

export interface Detail {
  object: K8sObject
  health: Health
  conditions?: Condition[]
  yaml: string
  usedBy: InboundRef[] | null
  findings: Finding[]
  resolved?: ResolvedCapabilities
  resolvedError?: string
}

// ---- signals -------------------------------------------------------------
//
// The console's read of Signal.spec/.status (platform/manager/api/v1alpha1/
// signal_types.go), verbatim — there is no BFF projection for this kind's
// own shape, unlike Detail's generic fields above. A Signal's `object.spec`
// and `object.status` on a Detail carry exactly these, passed through by the
// kube API untouched, so this file's job is only to NAME the shape the
// generic `K8sObject.spec`/`.status` (typed `unknown`) actually holds here.

export type SignalPhase = 'Pending' | 'Routed' | 'PartiallyRouted' | 'Dropped' | 'Failed'
export type SignalDropReason =
  | 'unclaimed' | 'ambiguous' | 'unaddressable' | 'cooldown' | 'capacity' | 'overflow' | 'exhausted'
export type ClaimantKind = 'Pipeline' | 'Coordinator'
export type ClaimantState = 'Routing' | 'Routed' | 'Failed' | 'Skipped'

export interface SignalClaimant {
  ref: { kind: ClaimantKind; name: string }
  state: ClaimantState
  /** Set once `state` is `Routed`. */
  conversationRef?: { name: string }
  /** Set for `Failed`/`Skipped`, verbatim from the manager — never paraphrased. */
  reason?: string
}

export interface SignalSpecWire {
  sourceRef: { name: string }
  adapter: string
  initiationId: string
  kind?: string
  title?: string
  severity?: string
  labels?: Record<string, string>
  reader?: string
  payload?: string
  signalId?: string
}

export interface SignalStatusWire {
  phase?: SignalPhase
  /** Set only alongside `phase: 'Dropped'`. */
  reason?: SignalDropReason
  /** Snapshotted once at the first routing attempt — empty while Pending or Dropped. */
  claimants?: SignalClaimant[]
  /** Processing attempts started, monotonic. */
  attempts?: number
  firstAttemptAt?: string
  /** Set by the write that first made the phase terminal. */
  completedAt?: string
  /** The leader identity that consumed it, and when. */
  consumedBy?: string
  consumedAt?: string
}

// ---- conversations -----------------------------------------------------------

export interface ThreadBinding {
  channel: string
  threadId: string
  /** How far this CHANNEL has read the thread — reading it elsewhere never clears it here. */
  readAt?: string
  /** A binding created after read reporting existed; one without it is treated as read. */
  readTracked?: boolean
}

/**
 * One message a run consumed, as the Conversation records it — the DURABLE
 * half of a conversation's questions, kept beside the run's own answer.
 * Absent on a run recorded before the manager kept them (`Run.inputs`,
 * `omitempty` on the console's own wire).
 */
export interface RecordedInput {
  id: string
  type?: string
  text?: string
  /** `text` is the beginning of a larger payload, not the whole of it. */
  truncated?: boolean
  /** The channel the message was typed on. Empty when no surface displayed
   * it — an alert, a job tick, a posted task, or a Coordinator's own
   * `invoke` (which addresses no human channel at all). */
  surface?: string
  sender?: string
  receivedAt?: string
}

export interface Run {
  runId: string
  jobKind?: string
  status: string
  exitCode?: number
  result?: string
  startedAt?: string
  finishedAt?: string
  /** The messages THIS run consumed — already on the wire
   * (`platform/console/conversations.go`'s `Run.Inputs`), not previously
   * modelled here. A member conversation's own task is recorded exactly
   * this way: it binds no human channel, so this is the only place its task
   * text lives. */
  inputs?: RecordedInput[]
  /** One entry per model call this run made. Absent — never an empty array —
   * when the runtime did not report this data for the run. */
  turns?: RunTurn[]
  /** One entry per tool invocation this run made, same absence rule as
   * `turns`. */
  toolCalls?: RunToolCall[]
}

export interface RunTurn {
  model?: string
  tokensIn?: number
  tokensOut?: number
  cacheReadTokens?: number
  cacheCreationTokens?: number
  stopReason?: string
}

export interface RunToolCall {
  tool?: string
  /** Empty means a BUILT-IN tool, never "missing data" — render accordingly. */
  server?: string
  durationMs?: number
  resultBytes?: number
}

export interface BlockedReason {
  reason: string
  detail?: string
  /** True for the subset that means "your volume is broken" rather than
   * "this pod had a bad day". */
  storage: boolean
}

/**
 * The console's read of `Conversation.spec.causedBy` — the immediate parent,
 * one hop, never the tree's ultimate root. A member's own `causedBy` may
 * itself be set, so the client walks it one hop at a time to reach the
 * uncaused root (design D-G).
 */
export interface Provenance {
  /** The parent conversation's name. */
  parent: string
  /** The parent Coordinator's `agents[]` entry this was invoked through. */
  entry: string
}

/**
 * The console's read of `Conversation.status.budget` — a Coordinator-rooted
 * conversation's own resource ceiling, PER LEVEL: nesting never pools a
 * budget across levels. Set only on a conversation that is itself a
 * Coordinator's root.
 */
export interface ConversationBudget {
  maxAgents?: number
  maxTurns?: number
  deadline?: string
  agentsInvoked?: number
  turns?: number
}

/**
 * The most recent counted-kind message (signal, agent, relay — see
 * `countedKinds` on the Go side) on a conversation's console thread — the
 * row's snippet, read or not. Never an ack: an ack is PRESENCE, not a line
 * of transcript.
 */
export interface LastMessage {
  kind: string
  sender?: string
  text: string
}

export interface ConversationSummary {
  name: string
  uid?: string
  title?: string
  profile?: string
  pipeline?: string
  /**
   * The SignalSource that opened this conversation. Empty on one a channel
   * started, and on any created before the manager recorded it — render as
   * absent, never guessed.
   */
  source?: string
  phase?: string
  inflight?: { runId: string; dispatchedAt?: string }
  runs?: Run[]
  runCount: number
  threads?: ThreadBinding[]
  runtimePod?: string
  lastActivity?: string
  created?: string
  queued: number
  joined: boolean
  consoleThread?: string
  errored: boolean
  /** Why the runtime could not start. Present means the conversation is not
   * merely queued — its pod could not come up, and this is the kubelet's own
   * reason for it. The 2026-08-20 outage showed a phase and nothing else. */
  blocked?: BlockedReason
  /** `unreadCount` is above zero. Observed conversations — no console thread
   * — are never unread. */
  unread: boolean
  /**
   * The number of counted-kind messages (signal, agent, relay) on the
   * CONSOLE's own thread, after the reader's watermark. An ack, a notice, a
   * console user's own words and a run event are never counted.
   *
   * Optional here only because older fixtures in this tree predate it —
   * the server always sends it, with no `omitempty` on its Go side.
   */
  unreadCount?: number
  /** The most recent counted-kind message on the console thread, read or
   * not — the row's snippet. Absent on a conversation with no console
   * thread, or with no counted message yet. */
  lastMessage?: LastMessage
  /** A run is inflight right now. Drawn apart from `unread` — a conversation
   * can be both, either or neither. Optional for the same fixture reason as
   * `unreadCount`; always sent. */
  presence?: boolean
  /** The requesting reader is who STARTED this conversation (its
   * `originReader`, in this console's own channel). The inbox's "Mine"
   * scope. Always false with no reader resolved. Optional for the same
   * fixture reason as `unreadCount`; always sent. */
  mine?: boolean
  /** The console thread's watermark, so a read is reported only when it advances. */
  readAt?: string
  ageSeconds: number
  toolsets?: string[]
  mcpConfigs?: string[]
  /** Deleted and held by its close-topics finalizer while threads are archived. */
  /** The conversation has a deletionTimestamp and is held by its close-topics
   * finalizer while its threads are archived. Named `closing` once, from when
   * /close deleted the conversation — those are two verbs now. */
  deleting: boolean

  /** "" unless this conversation is a Coordinator's ROOT. Independent of
   * `causedBy`: a nested Coordinator's root carries both. */
  coordinator?: string
  /** Set when this conversation was itself INVOKED as a member — the
   * immediate parent, one hop. There is no server-side tree endpoint; the
   * client walks this to the uncaused root (design D-G). */
  causedBy?: Provenance
  /** Set only on a conversation that is itself a Coordinator's root. */
  budget?: ConversationBudget
  /** When `escalate` opened this conversation's own thread. Empty on a
   * member, which bubbles instead of escalating. */
  escalatedAt?: string
  /** Why this conversation closed. Set by an ordinary /close only when the
   * caller gave one; always set by budget-exceeded and by a member's own
   * close. An UN-escalated root closing with a reason is marked distinctly
   * from an escalated one that opened a thread. */
  closeReason?: string
  /** One or two sentences of what this conversation is about, agent-written —
   * shown wherever a list would otherwise show only a name. */
  brief?: string
}

// ---- closing a batch ---------------------------------------------------------

/**
 * What a close batch asks for: NAMES the operator selected, and the opt-in that
 * abandons in-progress runs. No filter and no "everything matching" — what may
 * be closed is what was on screen.
 */
export interface CloseRequest {
  names: string[]
  includeWorking?: boolean
}

/** `closed` happened, `skipped` was declined and says why, `failed` was tried. */
export type CloseOutcome = 'closed' | 'deleted' | 'skipped' | 'failed'

export interface CloseResult {
  name: string
  outcome: CloseOutcome
  reason?: string
}

/** A mixed batch is the NORMAL outcome, so the result is per conversation. */
export interface CloseResponse {
  results: CloseResult[]
  closed: number
  skipped: number
  failed: number
}

/**
 * Deleting reclaims a conversation the manager has already CLOSED. `deleted`
 * replaces `closed` in the totals; the per-item shape is shared, because a
 * partial batch is the normal outcome of both.
 *
 * There is no bulk reopen: reopening re-materialises threads on every bound
 * channel, so it is a decision about one conversation.
 */
export interface DeleteResponse {
  results: CloseResult[]
  deleted: number
  skipped: number
  failed: number
}

export interface ConversationPage {
  items: ConversationSummary[]
  /** Every conversation, root or invoked member — what `items`/pagination
   * count against, since the tree is rebuilt client-side from the full flat
   * page. Never what a badge should read; see `unreadTotal` and `scopes`. */
  total: number
  /**
   * Unread, non-member, non-Closed roots, counted BEFORE any filter — a
   * count that moved because the view narrowed to one named scope would let
   * a filter hide a backlog without saying so. What the navigation rail's
   * badge reads (`useInboxCounts` in App.tsx), and exactly `scopes.open`
   * below — there is no longer a second, read-gated-differently number for
   * the Inbox's own Open row to read instead.
   *
   * The server no longer reads a `showClosed` request parameter at all: a
   * badge always promises exactly the rows its own list shows, and there is
   * no server-side knob left that could move this number out from under it.
   */
  unreadTotal: number
  offset: number
  limit: number
  facets: Record<string, string[]>
  /**
   * Present on the count-only form alone: the UNREAD count within every
   * fixed inbox scope (`open`, `working`, `mine`, `errored`, `closed`), plus
   * one entry keyed by name for every pipeline and coordinator a row
   * attributes to. `open` is unread roots with phase≠Closed — `unreadTotal`
   * above is that same number. `closed` is unread roots with phase=Closed —
   * a READ closed row belongs in the Closed list (the archive) but no
   * longer inflates this badge. There is no `incidents` scope: that concept
   * was removed from the inbox outright.
   */
  scopes?: Record<string, number>
}

// ---- marking a batch read ----------------------------------------------------

/**
 * Marking read takes NAMES from the selection, like closing. The watermark is
 * not sent: the server reads each conversation's own activity, so the browser
 * can never mark activity it did not render.
 */
export interface MarkReadRequest {
  names: string[]
}

export type ReadOutcome = 'marked' | 'skipped' | 'failed'

export interface ReadResult {
  name: string
  outcome: ReadOutcome
  reason?: string
}

export interface MarkReadResponse {
  results: ReadResult[]
  marked: number
  skipped: number
  failed: number
}

export interface Message {
  id: string
  thread: string
  /** "agent" | "user" | "notice" — who the bubble belongs to. */
  kind: string
  /**
   * Who sent it, when the kind alone would misname the speaker: a relayed
   * sibling-channel message ("<channel>/<user>"), or the neutral "manager" on
   * a signal card the manager itself appended (origin `manager`,
   * coordinator-move-per-turn) — read as a bare signal it would be attributed
   * to a SignalSource nobody declared.
   */
  sender?: string
  text: string
  at: string
  /** A locally-typed message the manager has not confirmed yet. */
  pending?: boolean
  /**
   * Actions this message OFFERS. Structured, not prose — the manager states
   * what is on offer and says nothing about how it looks.
   *
   * Additive: the message body already names every choice and its addressed
   * form, for surfaces that cannot render controls. These save the typing.
   */
  choices?: Choice[]
  /**
   * A SIGNAL's raw event document, carried apart from `text` so it can be put
   * behind a disclosure control.
   *
   * It is the tallest thing in an event card and the least often read. Left
   * inside the text it is a wall of JSON between the card and the reply box.
   */
  payload?: string
  /**
   * A SIGNAL's optional urgency rating — closed vocabulary (`critical` |
   * `error` | `warning` | `info`). Carried structured, like `payload`, so
   * the card can tint it rather than parsing it back out of `text`.
   *
   * Absent whenever the originating signal carried none, which is every
   * signal today — no shipped adapter sets it yet.
   */
  severity?: string
}

/**
 * One block of parsed agent output. Produced by `api/blocks.ts` IN THE BROWSER,
 * never received from the wire — the manager sends the agent's text as written.
 *
 * The section vocabulary is OPEN — every agent names its own sections for its
 * own job — so a label is rendered generically and this app carries no
 * knowledge of any particular agent's names.
 */
export interface Block {
  /** "title" — the heading. "details" — THE FOLD. Anything else is a section. */
  role: 'title' | 'section' | 'details'
  /** The agent's own name for a section, absent on title and details. */
  label?: string
  text: string
}

/** One offered action. */
export interface Choice {
  label: string
  /** The addressed text this choice stands for. */
  command: string
}

/**
 * The channel's general feed — `GET /api/channel/feed` — every thread-less
 * send the adapter parked on the `channel:<name>` pseudo-thread (a manager
 * notice with no conversation behind it, like an `/agents` reply). Mirrors
 * Telegram's general topic: just another thread, read with the SAME
 * `Message` shape and the SAME rendering components as a conversation's own
 * transcript (B1, UI half).
 */
export interface ChannelFeed {
  /** The served channel name, empty with none served yet (a fresh console
   * before the first refresh) — the feed degrades to empty rather than
   * erroring. */
  channel: string
  messages: Message[]
}

export interface ConversationDetail {
  conversation: ConversationSummary
  object: K8sObject
  yaml: string
  transcript: Message[] | null
  archived: boolean
  events: ActivityEvent[] | null
  runtimePodStatus?: { phase: string; problem: string; node: string }
  joinHint?: { reason: string; fix: string; note?: string }
}

export interface ConversationGraph extends Topology {
  events: ActivityEvent[] | null
  diverged: boolean
  pipeline?: string
  drift?: string[]
}

// ---- the stream --------------------------------------------------------------

/**
 * One CR change, carrying the object in the shapes the snapshots serve.
 *
 * A DISCRIMINATED UNION on purpose: a delete has no object to carry, so the
 * type system refuses a handler that reads one off it. The event used to be
 * `{type, kind, name}` for every case, and every consumer answered it with a
 * request for what it had just been told had changed.
 */
export type DeltaEvent =
  | {
      type: 'ADDED' | 'MODIFIED'
      kind: string
      name: string
      /** The row this object's listing shows. Absent for kinds with no listing. */
      row?: InventoryRow
      /** The kind page. Absent for pipelines, whose resolved capabilities are
       * the manager's answer and are fetched rather than streamed. */
      detail?: Detail
      /** Conversations only: the row its own listing shows. */
      conversationRow?: ConversationSummary
      /** Conversations only: the page, minus the transcript and the events —
       * both arrive on streams of their own. */
      conversationView?: Omit<ConversationDetail, 'transcript' | 'events'>
    }
  | { type: 'DELETED'; kind: string; name: string }
  | { type: 'RESYNC'; kind: string }

/** The stream's opening event, and its answer to a cursor it cannot serve. */
export interface ResyncEvent {
  reason: string
  cursor?: string
}

// ---- origination + session ---------------------------------------------------

export interface OriginationSource {
  name: string
  wired: boolean
  reason?: string
  message?: string
  pipeline?: string
  profile?: string
  patch?: string
}

export interface SourcesResponse {
  sources: OriginationSource[]
  canOriginate: boolean
  writeEnabled: boolean
}

/**
 * One thing a person may type, as the composer offers it.
 *
 * NAMED FOR WHAT IT IS. It used to be `Agent`, which was wrong twice: an agent
 * in this project is a DEFINITION inside a profile's repository, and this list
 * has never held one. What a message addresses is a PIPELINE.
 */
export interface VocabularyEntry {
  /** `builtin` for a manager command, `pipeline` for an addressable Pipeline,
   * `coordinator` for an addressable Coordinator — the two share one name
   * space and are addressed identically (manager's `chat/vocabulary.go`). */
  kind: 'builtin' | 'pipeline' | 'coordinator'
  name: string
  /** Menu text. For a pipeline, the profile answering for it. */
  description?: string
  /**
   * How this entry is RECOGNISED in a list — an emoji, or nothing.
   *
   * Declared on the Pipeline and published as-is. Drawing it is this surface's
   * decision: Telegram cannot put one in a command name and leads the
   * description with it instead.
   */
  icon?: string
  /**
   * Where the entry is valid: `general` is the composer that STARTS a
   * conversation, `thread` the one attached to an existing one. The two take
   * disjoint sets — addressing a Pipeline inside a thread is input for the
   * agent, and the commands that end or release a conversation have nothing to
   * act on outside one.
   */
  position: 'general' | 'thread'
  /** What tells two pipelines apart when their names do not. */
  profile?: string
}

export interface VocabularyResponse {
  entries: VocabularyEntry[]
  revision?: string
  /**
   * `(kind, name) -> icon` for every authored object, keyed `<kind>/<name>`
   * with the plural API kind string (`pipelines/p1`). Absent from the map
   * means "no such object", an empty string means "declares none" — design
   * D-4's fourth bullet. Resolving a kind default for an absent entry is the
   * caller's job, never this map's.
   */
  icons?: Record<string, string>
}

export type { Session } from '@agentops/console-sdk'

// ---- charts ------------------------------------------------------------------

export interface ChartSeries {
  labels: Record<string, string>
  points: { ts: number; value: number }[]
}

export interface ChartResponse {
  chart: string
  windowSeconds: number
  series: ChartSeries[]
  aggregate: boolean
  available: boolean
  error?: string
  fix?: string
}
