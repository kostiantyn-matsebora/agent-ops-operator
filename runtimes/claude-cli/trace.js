'use strict';

// The run trace sender (openspec/changes/runtime-trace, design.md D2/D7/D8):
// the runtime's OPTIONAL, fire-and-forget account of what the current
// inflight run is doing, batched and posted to $CONTROL_URL/work/trace.
//
// This file is a DELIBERATE duplicate of runtimes/claude/trace.js, the same
// way spin.js/report.js are already duplicated between the two directories
// — each runtime is its own self-contained npm package (structure.md), and
// claude-cli has no live SDK session to share one with.
//
// RT-6: tracing MUST NOT cost the run. emit() never awaits network I/O — it
// only ever buffers and arms a timer — and a failed or refused POST just
// drops the batch, never retries, never throws into the caller.
// RT-6.1: a 404 (an older manager with no route) ends sending for the
// CURRENT run only; the next beginRun() re-arms it, since an older manager
// is a fact about the deployment, not about any one run.
// D4: `seq` is assigned here, per run, strictly increasing from 1 — nobody
// else repairs a gap, so this is the one place a skipped number could leak
// one. It resets on beginRun(), never mid-run.
// D8: the bounds below are starting points pending measurement, named so a
// later change to the number touches one place.
const FLUSH_INTERVAL_MS = 100;
const MAX_BATCH_BYTES = 256 * 1024;
const MAX_ARGUMENTS_BYTES = 8 * 1024;
const MAX_OUTPUT_BYTES = 32 * 1024;

// truncate cuts a string to at most `limitBytes` UTF-8 bytes, dropping a
// trailing partial multi-byte sequence the byte-boundary slice may have cut
// through (it would otherwise decode as a replacement-character tail).
// Returns whether anything was actually removed, so the caller sets
// `truncated` only when it is true.
function truncate(s, limitBytes) {
  if (typeof s !== 'string' || Buffer.byteLength(s) <= limitBytes) return { value: s, cut: false };
  const value = Buffer.from(s).subarray(0, limitBytes).toString().replace(/\uFFFD+$/, '');
  return { value, cut: true };
}

// boundEvent applies D8's two per-event bounds before the event ever joins
// the batch — truncating here, rather than leaving it to the manager, means
// an oversized argument/output never costs the batch its own 400 refusal
// (API-14: a batch over bound is refused whole, never trimmed).
function boundEvent(event) {
  const out = { ...event };
  let cutAny = false;
  if (typeof out.arguments === 'string') {
    const r = truncate(out.arguments, MAX_ARGUMENTS_BYTES);
    out.arguments = r.value;
    cutAny = cutAny || r.cut;
  }
  if (typeof out.output === 'string') {
    const r = truncate(out.output, MAX_OUTPUT_BYTES);
    out.output = r.value;
    cutAny = cutAny || r.cut;
  }
  if (cutAny) out.truncated = true;
  return out;
}

async function defaultPost(url, body) {
  return fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
}

/**
 * newTraceSender returns the fire-and-forget emitter one pod's whole life
 * uses — `convo` is fixed (the pod's own CONVO_ID), `post` defaults to a
 * plain `fetch`-based client matching the one /work/done already uses
 * (reused, not a new HTTP dependency), and is overridable so a test never
 * makes a real network call.
 */
function newTraceSender({ convo, controlUrl, post = defaultPost, log = () => {} }) {
  let runId = null;
  let seq = 0;
  let stopped = false; // RT-6.1: a 404 for the CURRENT run only
  let queue = [];
  let queueBytes = 0;
  let timer = null;

  function byteSize(ev) {
    return Buffer.byteLength(JSON.stringify(ev));
  }

  function clearTimer() {
    if (!timer) return;
    clearTimeout(timer);
    timer = null;
  }

  // send is fired and never awaited by its caller (RT-6) — every failure
  // path below is swallowed here, so the promise this returns always
  // resolves and never rejects.
  async function send(events) {
    let res;
    try {
      res = await post(`${controlUrl}/work/trace`, { events });
    } catch (e) {
      log(`[trace] batch of ${events.length} event(s) not delivered: ${e.message} — dropped`);
      return;
    }
    if (res && res.status === 404) {
      stopped = true;
      log('[trace] /work/trace is 404 — stopping trace for this run');
      return;
    }
    if (res && !res.ok) {
      log(`[trace] batch of ${events.length} event(s) refused (${res.status}) — dropped`);
    }
  }

  function flush() {
    clearTimer();
    if (!queue.length) return;
    const events = queue;
    queue = [];
    queueBytes = 0;
    void send(events); // NOSONAR — fire-and-forget by design (RT-6)
  }

  function scheduleFlush() {
    if (timer) return;
    timer = setTimeout(flush, FLUSH_INTERVAL_MS);
    // A trace is an optional side channel, never a reason the process stays
    // alive — unref so a pending flush cannot block an otherwise-finished
    // idle exit (runLoop's `process.exit(0)`).
    if (typeof timer.unref === 'function') timer.unref();
  }

  return {
    // beginRun starts a fresh run's own sequence (D4) and re-arms sending —
    // a run ended by a 404 (RT-6.1) must not poison the next one.
    beginRun(id) {
      runId = id;
      seq = 0;
      stopped = false;
    },
    // emit is the one call the main loop makes per observed event. It only
    // ever enqueues: no promise, no await, nothing the caller can fail on.
    emit(event) {
      if (stopped || !runId) return;
      const bounded = boundEvent({ convo, runId, seq: ++seq, ...event });
      queue.push(bounded);
      queueBytes += byteSize(bounded);
      // D8: a full queue flushes NOW rather than waiting out the rest of
      // the interval, so one busy 100ms window still ships in bounded
      // batches instead of growing one unbounded body.
      if (queueBytes >= MAX_BATCH_BYTES) flush();
      else scheduleFlush();
    },
    // endRun is told when the run ends (succeeded, failed, or the process
    // closed) — it flushes whatever is buffered and drops the timer so
    // nothing leaks past the run it belonged to.
    endRun() {
      flush();
      runId = null;
    },
  };
}

module.exports = {
  newTraceSender, truncate, boundEvent,
  FLUSH_INTERVAL_MS, MAX_BATCH_BYTES, MAX_ARGUMENTS_BYTES, MAX_OUTPUT_BYTES,
};
