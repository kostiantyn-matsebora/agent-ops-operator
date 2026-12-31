'use strict';

// Trace sender for docs/contracts/runtime.md's `POST /work/trace` — the
// runtime's OPTIONAL live account of its own inflight run (design.md's D2,
// D4, D7, D8; RT-2, RT-6, RT-6.1). Independent of runtimes/pi's own
// trace.js — this is a self-contained component (structure.md), not a
// shared library, so the two files carry the same shape by hand rather than
// by import.
//
// ONE SENDER PER RUN, never reused across runs: `seq` (API-13, D4) and the
// 404 stop (RT-6.1) are both per-run facts, so a fresh run builds a fresh
// sender rather than resetting one.
//
// RT-6: tracing MUST NEVER cost the run. Every send here is fire-and-forget
// — `emit()` never awaits the network, a failed or refused POST just drops
// the batch it was carrying, and nothing here is retried. `flush()`'s own
// `fetch(...).then/.catch` runs independently of whatever the caller does
// next.

const FLUSH_INTERVAL_MS = 100; // D8
const MAX_BATCH_BYTES = 256 * 1024; // D8
const MAX_ARGS_BYTES = 8 * 1024; // D8
const MAX_OUTPUT_BYTES = 32 * 1024; // D8

// cutToBytes trims `value` to at most `maxBytes`, reporting whether it had
// to. The trailing replacement-character run a byte-boundary cut can leave
// is stripped rather than shipped — it is an artifact of the cut, not
// content the vendor produced.
function cutToBytes(value, maxBytes) {
  const buf = Buffer.from(value, 'utf8');
  if (buf.byteLength <= maxBytes) return { value, truncated: false };
  return { value: buf.subarray(0, maxBytes).toString('utf8').replace(/\uFFFD+$/, ''), truncated: true };
}

// withBound applies API-14's per-field bound to one trace event before it is
// queued, so a batch this sender assembles is never the one the manager
// refuses for exceeding it (API-14: "a batch still exceeding a bound MUST be
// refused, never trimmed by the manager" — the trimming happens HERE).
function withBound(event, field, maxBytes) {
  const raw = event[field];
  if (typeof raw !== 'string') return event;
  const { value, truncated } = cutToBytes(raw, maxBytes);
  return truncated ? { ...event, [field]: value, truncated: true } : event;
}

/**
 * createTraceSender returns one run's trace queue, posting batches to
 * `${controlUrl}/work/trace`. `convo`/`runId` are fixed for its whole life —
 * every event it builds carries them, per API-13.
 */
function createTraceSender(controlUrl, convo, runId) {
  let seq = 0;
  let batch = [];
  let batchBytes = 0;
  let timer = null;
  let stopped = false; // RT-6.1: a 404 ends sending for THIS run only

  function send(events) {
    const body = JSON.stringify({ events });
    fetch(`${controlUrl}/work/trace`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body })
      .then((res) => { if (res.status === 404) stopped = true; })
      .catch(() => {}); // a transport error just drops this batch (D7) — never a retry, never thrown
  }

  function flush() {
    if (timer) { clearTimeout(timer); timer = null; }
    if (!batch.length) return;
    const events = batch;
    batch = [];
    batchBytes = 0;
    send(events);
  }

  function scheduleFlush() {
    if (timer || stopped) return;
    timer = setTimeout(flush, FLUSH_INTERVAL_MS);
    // never the reason this process stays alive — an idle runtime with a
    // trace timer still armed must still be able to exit on its own TTL.
    if (typeof timer.unref === 'function') timer.unref();
  }

  // emit queues one event, assigning it the next sequence number. A single
  // event too large to ever fit in a batch (D8's 256 KiB) is dropped before
  // it is ever queued — holding it would only grow memory for a batch that
  // can never be sent, never mind retried.
  function emit(partial) {
    if (stopped) return;
    const candidate = { convo, runId, seq: seq + 1, ...partial };
    const size = Buffer.byteLength(JSON.stringify(candidate));
    if (size > MAX_BATCH_BYTES) return;
    seq += 1;
    if (batch.length && batchBytes + size > MAX_BATCH_BYTES) flush();
    batch.push(candidate);
    batchBytes += size;
    if (batchBytes >= MAX_BATCH_BYTES) { flush(); return; }
    scheduleFlush();
  }

  return {
    thinking(text) { emit({ kind: 'thinking', text }); },
    text(text) { emit({ kind: 'text', text }); },
    toolStart(toolCallId, tool, args) {
      emit(withBound({ kind: 'tool.start', toolCallId, tool, arguments: args }, 'arguments', MAX_ARGS_BYTES));
    },
    toolUpdate(toolCallId, output) {
      emit(withBound({ kind: 'tool.update', toolCallId, output }, 'output', MAX_OUTPUT_BYTES));
    },
    toolEnd(toolCallId, success, output) {
      emit(withBound({ kind: 'tool.end', toolCallId, success, output }, 'output', MAX_OUTPUT_BYTES));
    },
    // end stops this sender for good, once the run it was built for has
    // finished — whatever is still buffered gets one last fire-and-forget
    // flush, never awaited: the run has already settled, so nothing here
    // may delay its completion report.
    end() {
      flush();
      stopped = true;
    },
  };
}

module.exports = {
  createTraceSender,
  cutToBytes,
  FLUSH_INTERVAL_MS, MAX_BATCH_BYTES, MAX_ARGS_BYTES, MAX_OUTPUT_BYTES,
};
