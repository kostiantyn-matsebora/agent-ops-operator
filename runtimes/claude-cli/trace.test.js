// cd runtimes/claude && node --test *.test.js
//
// openspec/changes/runtime-trace, tasks.md 3.1/3.3 — the trace sender's own
// behaviour, isolated from the SDK entirely: `post` is injected, so none of
// this ever reaches a real network socket.
'use strict';

const test = require('node:test');
const assert = require('node:assert');

const { newTraceSender, truncate, boundEvent, MAX_BATCH_BYTES, MAX_ARGUMENTS_BYTES, MAX_OUTPUT_BYTES } = require('./trace');

function fakePost(responses) {
  const calls = [];
  return {
    calls,
    post: async (url, body) => {
      calls.push({ url, body });
      const next = responses.shift();
      if (next === undefined) return { ok: true, status: 200 };
      if (next instanceof Error) throw next;
      return next;
    },
  };
}

// ---- truncate / boundEvent --------------------------------------------------

test('truncate leaves a short string untouched', () => {
  const r = truncate('hi', 10);
  assert.strictEqual(r.value, 'hi');
  assert.strictEqual(r.cut, false);
});

test('truncate cuts a string over the byte limit and reports it', () => {
  const r = truncate('a'.repeat(20), 10);
  assert.strictEqual(Buffer.byteLength(r.value), 10);
  assert.strictEqual(r.cut, true);
});

test('truncate drops a trailing partial multi-byte sequence rather than emitting a replacement character', () => {
  // '€' is 3 bytes in UTF-8 — cutting at 11 bytes splits the last one.
  const s = 'a'.repeat(10) + '€€';
  const r = truncate(s, 11);
  assert.strictEqual(r.value, 'a'.repeat(10));
  assert.ok(!r.value.includes('\uFFFD'));
});

test('boundEvent truncates arguments over its bound and marks truncated', () => {
  const ev = boundEvent({ kind: 'tool.start', arguments: 'x'.repeat(MAX_ARGUMENTS_BYTES + 100) });
  assert.strictEqual(Buffer.byteLength(ev.arguments), MAX_ARGUMENTS_BYTES);
  assert.strictEqual(ev.truncated, true);
});

test('boundEvent truncates output over its bound and marks truncated', () => {
  const ev = boundEvent({ kind: 'tool.end', output: 'y'.repeat(MAX_OUTPUT_BYTES + 100) });
  assert.strictEqual(Buffer.byteLength(ev.output), MAX_OUTPUT_BYTES);
  assert.strictEqual(ev.truncated, true);
});

test('boundEvent leaves a within-bound event untouched, no truncated flag', () => {
  const ev = boundEvent({ kind: 'tool.start', arguments: '{}' });
  assert.strictEqual(ev.arguments, '{}');
  assert.strictEqual(ev.truncated, undefined);
});

// ---- newTraceSender ---------------------------------------------------------

test('emit before beginRun is a no-op — nothing queued, nothing sent', async () => {
  const { calls, post } = fakePost([]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.emit({ kind: 'text', text: 'hi' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 0);
});

test('emit assigns convo/runId and an increasing per-run seq, flushed on the timer', async () => {
  const { calls, post } = fakePost([]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'thinking', text: 'thinking...' });
  sender.emit({ kind: 'text', text: 'done' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1, 'one flush for one batch');
  const { events } = calls[0].body;
  assert.strictEqual(events.length, 2);
  assert.deepStrictEqual(events.map((e) => [e.convo, e.runId, e.seq, e.kind]), [
    ['convo-1', 'run-1', 1, 'thinking'],
    ['convo-1', 'run-1', 2, 'text'],
  ]);
});

test('seq resets to 1 on a new run', async () => {
  const { calls, post } = fakePost([]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'text', text: 'a' });
  sender.endRun();
  sender.beginRun('run-2');
  sender.emit({ kind: 'text', text: 'b' });
  sender.endRun();
  await new Promise((r) => setTimeout(r, 10));
  assert.strictEqual(calls.length, 2);
  assert.strictEqual(calls[0].body.events[0].seq, 1);
  assert.strictEqual(calls[1].body.events[0].seq, 1);
  assert.strictEqual(calls[1].body.events[0].runId, 'run-2');
});

test('endRun flushes immediately, with no further wait on the 100ms timer', async () => {
  const { calls, post } = fakePost([]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'text', text: 'a' });
  sender.endRun();
  // Give the fire-and-forget promise a microtask turn, well under the
  // flush interval, to prove the send already happened.
  await Promise.resolve();
  await Promise.resolve();
  assert.strictEqual(calls.length, 1);
});

test('endRun leaks no timer — nothing sent again after a second wait', async () => {
  const { calls, post } = fakePost([]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'text', text: 'a' });
  sender.endRun();
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1, 'no second flush from a leaked timer');
});

// "a full queue" (tasks.md 3.1): enough buffered bytes before the timer
// fires forces an EARLY flush, so one busy window ships as more than one
// bounded batch instead of growing past the bound.
test('a full queue flushes early, before the 100ms interval, in more than one batch', async () => {
  const { calls, post } = fakePost([]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  // Each output is bounded to 32KiB; enough of them cross the 256KiB batch
  // bound well before the flush timer would fire on its own.
  const big = 'o'.repeat(32 * 1024);
  for (let i = 0; i < 9; i++) sender.emit({ kind: 'tool.end', toolCallId: `c${i}`, output: big });
  // No `await` on a timer here — the overflow flush already ran synchronous
  // with the emit call that crossed the bound.
  assert.ok(calls.length >= 1, 'the overflow flush already happened, with no wait');
  // The remainder still queued (under the 9th event's own partial batch)
  // reaches the manager on the ordinary interval timer.
  await new Promise((r) => setTimeout(r, 150));
  assert.ok(calls.length >= 2, 'the early overflow flush plus at least one more for the remainder');
  const sent = calls.reduce((n, c) => n + c.body.events.length, 0);
  assert.strictEqual(sent, 9, 'every event reaches a batch, just split across more than one');
});

// a failure (tasks.md 3.1)
test('a rejected post drops the batch silently — emit never throws, no retry', async () => {
  const { calls, post } = fakePost([new Error('ECONNREFUSED')]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post, log: () => {} });
  sender.beginRun('run-1');
  assert.doesNotThrow(() => sender.emit({ kind: 'text', text: 'a' }));
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1, 'one attempt, never retried');
  // The run keeps going regardless — a later event in the SAME run still
  // queues and flushes normally (RT-6: a failed send ends nothing on its
  // own, only a 404 does).
  sender.emit({ kind: 'text', text: 'b' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 2);
});

test('a non-2xx, non-404 response drops the batch silently, same as a transport failure', async () => {
  const { calls, post } = fakePost([{ ok: false, status: 500, text: async () => 'boom' }]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'text', text: 'a' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1);
  sender.emit({ kind: 'text', text: 'b' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 2, 'a 500 does not stop the run either, only a 404 does (RT-6.1)');
});

// a 404 (tasks.md 3.1 / RT-6.1)
test('a 404 ends sending for the current run only — a later emit in the same run is a no-op', async () => {
  const { calls, post } = fakePost([{ ok: false, status: 404 }]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'text', text: 'a' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1);

  sender.emit({ kind: 'text', text: 'b' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1, 'stopped for this run — no second send attempted');
});

test('a 404 on one run does not stop the NEXT run — beginRun re-arms sending', async () => {
  const { calls, post } = fakePost([{ ok: false, status: 404 }]);
  const sender = newTraceSender({ convo: 'convo-1', controlUrl: 'http://x', post });
  sender.beginRun('run-1');
  sender.emit({ kind: 'text', text: 'a' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 1);

  sender.beginRun('run-2');
  sender.emit({ kind: 'text', text: 'b' });
  await new Promise((r) => setTimeout(r, 150));
  assert.strictEqual(calls.length, 2, 'the new run sends normally');
  assert.strictEqual(calls[1].body.events[0].runId, 'run-2');
});
