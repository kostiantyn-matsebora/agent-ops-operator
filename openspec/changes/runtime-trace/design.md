## Context

- Each runtime sees vendor events and prints a line per tool call to stdout.
- The run report carries facts only, after the run ends.
- The activity log is a small, lossy ring buffer for hops.
- `/work*` carries no credential. The NetworkPolicy guards it.
- A caused conversation binds no human channel.

## Prototype

`mockup/runtime-trace.html`, in this change. Open it in a browser.

- **The mockup is the reference for COMPOSITION:** order, card states, collapsed output (4 preview lines), the thinking block, placement below the transcript.
- **The specs are the reference for BEHAVIOUR.**

It is deliberately NOT the target here:

| Mockup | Console |
|---|---|
| wire panel, pause, speed, restart, theme buttons | do not exist |
| "Refresh browser" and "Expire history" buttons | simulate a reload and history loss, not controls |
| level switch in a top bar | in the conversation header |
| settings reset on reload | saved in the browser |
| the answer is never streamed | streamed text is replaced by the reply when it lands |
| hand-picked colours | the console's `--ao-*` tokens |

## Goals / Non-Goals

**Goals:** a live, pi-like trace in the console from every runtime, with nothing kept server-side.

**Non-Goals:**

- Replay, history after a reload, or an audit record.
- Redaction.
- A server-side or per-wiring level.
- A trace in Telegram or any other chat surface.
- Turning model thinking on. The trace observes the run as it is configured.

## Decisions

### D1. A path of its own, not the activity log
Token deltas would evict real hops and force resyncs. Telemetry also forbids content. The activity log and its requirements stay as they are.

### D2. The runtime posts batches to `POST /work/trace`
- Alternative: parse stdout. It needs a reader in the pod, and the consumer sidecar that would have been one is not being built.
- The `context-sync` proxy forwards the route unchanged.

### D3. The manager fans out and keeps nothing
- One bounded queue per subscriber. A full queue drops events.
- No ring, no replay, no disk, no log line with content.
- Both routes go through the leader proxy, so they meet in one process.

### D4. Gaps are visible, never repaired
Each event carries a per-run sequence number. A hole tells the console to mark the trace as incomplete.

### D5. Subscribing is the opt-in
`GET /channel/trace/stream` under adapter authentication. No CRD field.

| Subscriber | Receives |
|---|---|
| adapter with `stateAccess` | every conversation, which it can already read |
| any other adapter | conversations bound to its channels, and their members |

### D6. The post has the same trust as `/work/done`
The manager accepts events only for the conversation's inflight run. A pod that knows another conversation's id and run id could forge trace lines. This is recorded in `docs/security.md`, tracked as task 7.2.

### D7. Tracing never costs the run
The runtime sends from a bounded queue without waiting. A failure drops the batch. A `404` from an older manager stops sending for that run.

### D8. Bounds

| Bound | Value |
|---|---|
| flush interval | 100 ms |
| batch | 256 KiB |
| one tool call's arguments | 8 KiB |
| one tool call's output | 32 KiB |

Cut content is marked `truncated`. The values are starting points, to be confirmed by the measurement task.

### D9. The level is a view filter
Every event is delivered and held. Switching changes what is drawn, so switching back restores it.

### D10. The browser holds history for the life of the tab
Memory only, bounded, oldest runs dropped first with a marker. Only the two settings go to local storage.

### D11. Each runtime emits what its vendor exposes

| Runtime | State of knowledge |
|---|---|
| `pi` | thinking, text and partial tool output exist in the installed types |
| `claude`, `claude-cli` | unverified, likely needs partial messages enabled |
| `copilot` | unverified, likely needs streaming enabled |
| `ollama` | owns its tools and text. Thinking is unverified |

Each runtime's first task is to verify this against the installed SDK.

## Risks / Trade-offs

- **[Secrets reach console users]** → accepted. Declared in `docs/security.md`, never stored.
- **[Volume on the manager]** → batching, bounds and drop-on-full. Measured before release.
- **[Enabling streaming changes a run's behaviour]** → each runtime proves its report and reply are unchanged.
- **[A reload blanks the trace]** → accepted. The reply and run record are unaffected.

## Migration Plan

Manager first, then console and runtimes in any order. An older runtime sends nothing, and a newer one stops on `404`. Rollback needs no data step.
