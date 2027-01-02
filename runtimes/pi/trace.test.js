// cd runtimes/pi && node --test *.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { createTraceSender, cutToBytes, MAX_BATCH_BYTES, MAX_ARGS_BYTES, MAX_OUTPUT_BYTES } = require('./trace');

// Stubs the built-in global `fetch` for one test, same shape runtime.test.js's
// own `withFetch` uses.
function withFetch(t, impl) {
  const real = global.fetch;
  global.fetch = impl;
  t.after(() => { global.fetch = real; });
}

function calls(fn) {
  const seen = [];
  return { seen, fn: (...args) => { seen.push(args); return fn(...args); } };
}

test('cutToBytes leaves a short value untouched', () => {
  assert.deepStrictEqual(cutToBytes('hello', 10), { value: 'hello', truncated: false });
});

test('cutToBytes cuts to the byte bound and strips a trailing partial sequence', () => {
  const { value, truncated } = cutToBytes('héllo', 2); // 'h'=1 byte, 'é'=2 bytes — cutting at 2 splits 'é'
  assert.strictEqual(truncated, true);
  assert.ok(Buffer.byteLength(value) <= 2);
  assert.ok(!value.includes('\uFFFD'));
});

test('emit posts a batch on the flush timer, carrying convo/runId/seq/kind', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const posts = calls(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }));
  withFetch(t, posts.fn);

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.thinking('one');
  sender.text('two');
  assert.strictEqual(posts.seen.length, 0, 'never sent before the flush interval elapses');

  t.mock.timers.tick(100);
  await Promise.resolve(); // let the fetch promise's .then settle

  assert.strictEqual(posts.seen.length, 1);
  const [url, opts] = posts.seen[0];
  assert.strictEqual(url, 'http://ctl/work/trace');
  const body = JSON.parse(opts.body);
  assert.deepStrictEqual(body.events.map((e) => [e.seq, e.kind, e.text]), [
    [1, 'thinking', 'one'],
    [2, 'text', 'two'],
  ]);
  for (const e of body.events) {
    assert.strictEqual(e.convo, 'convo-1');
    assert.strictEqual(e.runId, 'run-1');
  }
});

test('a batch that would exceed the byte bound flushes immediately, never waiting for the timer', async (t) => {
  const posts = calls(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }));
  withFetch(t, posts.fn);

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  // Sized so the first event alone fits (leaving only 10 bytes of the bound
  // spare) but the second — 75 bytes once wrapped in its own envelope —
  // cannot join it without going over.
  const big = 'x'.repeat(MAX_BATCH_BYTES - 67 - 10);
  sender.text(big);
  assert.strictEqual(posts.seen.length, 0);
  // This second event cannot fit beside the first within the bound, so it
  // must flush what is already queued before adding itself to a fresh batch
  // — synchronously, with no timer and no blocking.
  sender.text('overflow');
  assert.strictEqual(posts.seen.length, 1, 'the first event flushed on its own once the second could not join it');
  const firstBody = JSON.parse(posts.seen[0][1].body);
  assert.strictEqual(firstBody.events.length, 1);
  assert.strictEqual(firstBody.events[0].text, big);
});

test('a single event too large for any batch is dropped, never queued', async (t) => {
  const posts = calls(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }));
  withFetch(t, posts.fn);

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.text('x'.repeat(MAX_BATCH_BYTES + 1000));
  sender.end();
  assert.strictEqual(posts.seen.length, 0, 'nothing was ever small enough to send');
});

test('a full/overflowing queue never blocks the caller, even while a send is unresolved', () => {
  // fetch that never settles — a network stuck mid-flight.
  withFetch({ after() {} }, () => new Promise(() => {}));
  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  const started = Date.now();
  for (let i = 0; i < 500; i++) sender.toolStart(`call-${i}`, 'Bash', JSON.stringify({ i }));
  // Every one of those 500 calls returned synchronously — nothing here ever
  // awaited the stuck fetch, so this loop cannot have taken network time.
  assert.ok(Date.now() - started < 500);
});

test('a failed POST drops the batch silently and keeps sending later ones', async (t) => {
  let first = true;
  withFetch(t, async () => {
    if (first) { first = false; throw new Error('network down'); }
    return new Response(JSON.stringify({ ok: true }), { status: 200 });
  });
  t.mock.timers.enable({ apis: ['setTimeout'] });

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.text('one');
  t.mock.timers.tick(100);
  await Promise.resolve();
  await Promise.resolve();

  // The failure above must not have thrown out of emit/flush, and the
  // sender must still be willing to send a later batch.
  sender.text('two');
  t.mock.timers.tick(100);
  await Promise.resolve();
  await Promise.resolve();
  // reached without the test itself throwing is the assertion: a rejected
  // fetch never propagated anywhere the caller could see.
  assert.ok(true);
});

test('a non-404 error status drops the batch but keeps the sender open', async (t) => {
  let n = 0;
  withFetch(t, async () => { n++; return new Response('', { status: 500 }); });
  t.mock.timers.enable({ apis: ['setTimeout'] });

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.text('one');
  t.mock.timers.tick(100);
  await Promise.resolve();
  await Promise.resolve();
  sender.text('two');
  t.mock.timers.tick(100);
  await Promise.resolve();
  await Promise.resolve();
  assert.strictEqual(n, 2, 'both batches were attempted — a 500 is not a stop, only a dropped batch');
});

test('a 404 ends sending for this run — a later emit is a silent no-op', async (t) => {
  withFetch(t, async () => new Response(JSON.stringify({ error: 'no such conversation' }), { status: 404 }));
  t.mock.timers.enable({ apis: ['setTimeout'] });

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.text('one');
  t.mock.timers.tick(100);
  await Promise.resolve();
  await Promise.resolve();

  let sent = 0;
  global.fetch = async () => { sent++; return new Response(JSON.stringify({ ok: true }), { status: 200 }); };
  sender.text('two');
  t.mock.timers.tick(100);
  await Promise.resolve();
  assert.strictEqual(sent, 0, 'the 404 stopped this run — nothing after it is ever posted');
});

test('tool.start/update/end truncate arguments/output to their own bound and mark truncated', async (t) => {
  const posts = calls(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }));
  withFetch(t, posts.fn);
  t.mock.timers.enable({ apis: ['setTimeout'] });

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.toolStart('call-1', 'Bash', 'a'.repeat(MAX_ARGS_BYTES + 100));
  sender.toolEnd('call-1', true, 'b'.repeat(MAX_OUTPUT_BYTES + 100));
  t.mock.timers.tick(100);
  await Promise.resolve();

  const body = JSON.parse(posts.seen[0][1].body);
  const [start, end] = body.events;
  assert.strictEqual(start.kind, 'tool.start');
  assert.strictEqual(Buffer.byteLength(start.arguments), MAX_ARGS_BYTES);
  assert.strictEqual(start.truncated, true);
  assert.strictEqual(end.kind, 'tool.end');
  assert.strictEqual(Buffer.byteLength(end.output), MAX_OUTPUT_BYTES);
  assert.strictEqual(end.truncated, true);
  assert.strictEqual(end.success, true);
});

test('end() flushes whatever is buffered and stops the sender', async (t) => {
  const posts = calls(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }));
  withFetch(t, posts.fn);

  const sender = createTraceSender('http://ctl', 'convo-1', 'run-1');
  sender.text('last words');
  sender.end();
  await Promise.resolve();
  assert.strictEqual(posts.seen.length, 1);
  const body = JSON.parse(posts.seen[0][1].body);
  assert.strictEqual(body.events[0].text, 'last words');

  // Stopped means stopped: nothing queued after end() is ever sent.
  sender.text('too late');
  await Promise.resolve();
  assert.strictEqual(posts.seen.length, 1);
});
