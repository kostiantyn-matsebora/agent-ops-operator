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
| `pi` | confirmed against installed `@earendil-works/pi-coding-agent` 1.5.2: `AgentSession`'s `message_update` event carries genuine `text_delta`/`thinking_delta` chunks (`@earendil-works/pi-agent-core`'s `AssistantMessageEvent`), and `tool_execution_start`/`tool_execution_update`/`tool_execution_end` carry real arguments and output — `tool_execution_update`'s `partialResult` is pi's own built-in `bash` tool streaming its running output through the SDK's `onUpdate` callback (confirmed in `bash.js`). All five kinds emitted |
| `claude`, `claude-cli` | confirmed against installed `@anthropic-ai/claude-agent-sdk` 0.3.310's `sdk.d.ts`/`messages.d.ts`: a complete `assistant` message's `content` already carries `text`/`tool_use` blocks, plus a `{signature, thinking}` `thinking` block whenever the model's own (adaptive-by-default) thinking behaviour produces one — all without `includePartialMessages`, which is left OFF in both (D7 risk: turning it on is NOT confirmed inert, since it swaps in an additional incremental `stream_event`/`SDKPartialAssistantMessage` stream and nothing establishes the final messages stay byte-identical with it on). The matching `tool_result` arrives on the NEXT `user`-role message, keyed by `tool_use_id` — the same pairing `report.js`'s `newCallRecorder` already relies on for `toolCalls[]`. `claude-cli` reads the identical shape off its already-requested `--output-format stream-json --verbose` stdout, naturally incremental since it is a live pipe rather than a buffered response, and it skips `--include-partial-messages` too, for the same unconfirmed-inertness reason (no `claude` binary available in this sandbox to verify against directly). Both emit `thinking`/`text`/`tool.start`/`tool.end`, and both omit `tool.update` — it needs exactly the partial/streaming mode neither turns on |
| `copilot` | confirmed against installed `@github/copilot-sdk` 1.0.11: `assistant.message_delta`/`assistant.reasoning_delta` carry genuine incremental text/reasoning chunks, gated behind the session's own `streaming: true` (the SDK's README: additive only — the final `assistant.message`/`assistant.reasoning` events "are always sent regardless of streaming setting"), and `tool.execution_start`/`tool.execution_partial_result`/`tool.execution_complete` carry real arguments and output, unconditional on `streaming`. All five kinds emitted. Reasoning deltas are themselves model-dependent per the vendor's own doc — a model that never deltas its reasoning shows no `thinking` trace for that run, which this runtime reports honestly by omission (`RT-7`) rather than falling back to the complete event and risking a duplicate |
| `ollama` | verified against `github.com/ollama/ollama/api`'s wire types: tool calls arrive complete in one chunk (docs/api.md's streaming-with-tools example), so only `tool.start`/`tool.end` are emitted, never `tool.update`. `Message.Thinking` exists on the wire but is populated only when `ChatRequest.Think` is set, which this runtime's own request never does and must not start doing as a side effect of tracing (RT-8, the non-goal above) — so no `thinking` event is emitted |

Each runtime's first task is to verify this against the installed SDK.

## Risks / Trade-offs

- **[Secrets reach console users]** → accepted. Declared in `docs/security.md`, never stored.
- **[Volume on the manager]** → batching, bounds and drop-on-full. Measured before release.
- **[Enabling streaming changes a run's behaviour]** → each runtime proves its report and reply are unchanged.
- **[A reload blanks the trace]** → accepted. The reply and run record are unaffected.

## Migration Plan

Manager first, then console and runtimes in any order. An older runtime sends nothing, and a newer one stops on `404`. Rollback needs no data step.
