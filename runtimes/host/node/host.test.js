// cd runtimes/host/node && node --test host.test.js trim.test.js
//
// One test per status code and scenario of openspec specs/runtime-host.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const { createHost, parseAddr, DEFAULT_ADDR, DEFAULT_CANCEL_SETTLE_MS } = require('./index');

function call(port, method, path, body) {
  return new Promise((resolve, reject) => {
    const data = body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body);
    const req = http.request({ host: '127.0.0.1', port, method, path, headers: data ? { 'Content-Type': 'application/json' } : {} }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        const text = Buffer.concat(chunks).toString('utf8');
        let json;
        try { json = JSON.parse(text); } catch { json = undefined; }
        resolve({ status: res.statusCode, headers: res.headers, body: json });
      });
    });
    req.on('error', reject);
    if (data) req.write(data);
    req.end();
  });
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function until(fn, what) {
  for (let i = 0; i < 200; i++) {
    if (await fn()) return;
    await sleep(10);
  }
  assert.fail(`timed out waiting for ${what}`);
}

// start builds a host around a scripted harness. `gate` lets a test hold an execute open.
async function start(t, over = {}) {
  const exits = [];
  const calls = { execute: [], shutdown: 0 };
  const harness = {
    ready: over.ready || (async () => {}),
    execute: over.execute || (async (unit) => { calls.execute.push(unit); return { status: 'succeeded', result: 'done' }; }),
    ...(over.noShutdown ? {} : { shutdown: async () => { calls.shutdown++; } }),
  };
  const host = createHost({
    harness, addr: '127.0.0.1:0', exit: (c) => exits.push(c), log: () => {}, cancelSettleMs: 60, retryAfterSeconds: 3, ...over.opts,
  });
  const { port } = await host.listen();
  t.after(() => host.close());
  return { host, port, exits, calls };
}

// holdOpen: an execute that stays running until released, honouring abort when told to.
function holdOpen({ honourAbort }) {
  let release;
  const started = [];
  const execute = (unit, { signal }) => new Promise((resolve, reject) => {
    started.push({ unit, signal });
    release = resolve;
    if (honourAbort) signal.addEventListener('abort', () => reject(new Error('aborted')));
  });
  return { execute, started, release: (v) => release(v) };
}

const UNIT = { runId: 'r1', promptText: 'hi' };

// ---- POST /run ---------------------------------------------------------------------

test('POST /run answers 202 with a Location and a Retry-After, and the run reads running', async (t) => {
  const h = holdOpen({ honourAbort: true });
  const { port } = await start(t, { execute: h.execute });
  const r = await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  assert.strictEqual(r.status, 202);
  assert.strictEqual(r.headers.location, '/run/r1');
  assert.strictEqual(r.headers['retry-after'], '3');
  assert.deepStrictEqual(r.body, { runId: 'r1', state: 'running' });
  const s = await call(port, 'GET', '/run/r1');
  assert.strictEqual(s.status, 200);
  assert.strictEqual(s.body.state, 'running');
  assert.strictEqual(s.headers['retry-after'], '3');
  assert.deepStrictEqual(h.started[0].unit, UNIT);
});

test('the run reads completed with its report once the unit ends, and the report carries the run id', async (t) => {
  const { port } = await start(t);
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'completed', 'completed');
  const s = await call(port, 'GET', '/run/r1');
  assert.strictEqual(s.headers['retry-after'], undefined);
  assert.deepStrictEqual(s.body.report, { runId: 'r1', status: 'succeeded', result: 'done' });
});

test('an agent-level failed report is a completed run', async (t) => {
  const { port } = await start(t, { execute: async () => ({ status: 'failed', exitCode: 1, result: 'nope' }) });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state !== 'running', 'terminal');
  const s = (await call(port, 'GET', '/run/r1')).body;
  assert.strictEqual(s.state, 'completed');
  assert.strictEqual(s.report.status, 'failed');
});

test('the same run id reattaches: 202, the same Location, no second run', async (t) => {
  const h = holdOpen({ honourAbort: true });
  const { port } = await start(t, { execute: h.execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  const again = await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  assert.strictEqual(again.status, 202);
  assert.strictEqual(again.headers.location, '/run/r1');
  assert.strictEqual(h.started.length, 1);
});

test('the same run id after the run ended still reattaches and starts nothing', async (t) => {
  const { port, calls } = await start(t);
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'completed', 'completed');
  const again = await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  assert.strictEqual(again.status, 202);
  assert.strictEqual(again.body.state, 'completed');
  assert.strictEqual(calls.execute.length, 1);
});

test('a different run id while one runs answers 409 naming the running run', async (t) => {
  const h = holdOpen({ honourAbort: true });
  const { port } = await start(t, { execute: h.execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  const r = await call(port, 'POST', '/run', { runId: 'r2', unit: UNIT });
  assert.strictEqual(r.status, 409);
  assert.deepStrictEqual(r.body, { error: 'busy', runId: 'r1' });
  assert.strictEqual(h.started.length, 1);
});

test('terminal state is kept until the next POST /run, which replaces it', async (t) => {
  const { port } = await start(t);
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'completed', 'completed');
  const a = await call(port, 'GET', '/run/r1');
  await sleep(30);
  assert.deepStrictEqual((await call(port, 'GET', '/run/r1')).body, a.body);
  assert.strictEqual((await call(port, 'POST', '/run', { runId: 'r2', unit: UNIT })).status, 202);
  assert.strictEqual((await call(port, 'GET', '/run/r1')).status, 404);
  assert.strictEqual((await call(port, 'GET', '/run/r2')).status, 200);
});

test('the report is trimmed to the bounds once, in the host', async (t) => {
  const big = {
    status: 'succeeded', result: 'x'.repeat(5000), brief: 'b'.repeat(2000),
    turns: Array.from({ length: 300 }, () => ({ model: 'm'.repeat(400), tokensIn: -4, tokensOut: 2 })),
    toolCalls: Array.from({ length: 250 }, () => ({ tool: 't' })),
  };
  const { port } = await start(t, { execute: async () => big });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'completed', 'completed');
  const { report } = (await call(port, 'GET', '/run/r1')).body;
  assert.strictEqual(report.turns.length, 200);
  assert.strictEqual(report.toolCalls.length, 200);
  assert.strictEqual(report.turns[0].model.length, 200);
  assert.deepStrictEqual(report.turns[0].tokensIn, undefined);
  assert.strictEqual(Buffer.byteLength(report.result), 2000);
  assert.strictEqual(Buffer.byteLength(report.brief), 512);
});

test('a harness that rejects makes the run failed with a reason and no report', async (t) => {
  const { port } = await start(t, { execute: async () => { throw new Error('sdk down'); } });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'failed', 'failed');
  const s = (await call(port, 'GET', '/run/r1')).body;
  assert.strictEqual(s.reason, 'harness-error');
  assert.match(s.detail, /sdk down/);
  assert.strictEqual(s.report, undefined);
});

test('a harness that returns nothing makes the run failed, not completed', async (t) => {
  const { port } = await start(t, { execute: async () => undefined });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'failed', 'failed');
});

test('POST /run answers 400 for malformed JSON, a missing run id and a non-object unit', async (t) => {
  const { port } = await start(t);
  for (const body of ['{nope', '[]', { unit: UNIT }, { runId: '', unit: UNIT }, { runId: 7, unit: UNIT }, { runId: 'r1' }, { runId: 'r1', unit: 'x' }, { runId: 'r1', unit: [] }]) {
    const r = await call(port, 'POST', '/run', body);
    assert.strictEqual(r.status, 400, JSON.stringify(body));
    assert.ok(r.body.error);
  }
});

test('POST /run answers 413 for a body over the limit', async (t) => {
  const { port } = await start(t);
  const net = require('node:net');
  const answer = await new Promise((resolve, reject) => {
    const size = 9 * 1024 * 1024;
    const sock = net.connect(port, '127.0.0.1');
    let head = '';
    sock.on('data', (c) => { head += c.toString('latin1'); });
    // The server closes once it has answered, so a write after that may fail.
    sock.on('error', () => {});
    sock.on('close', () => resolve(head));
    setTimeout(() => { sock.destroy(); reject(new Error('no answer')); }, 5000).unref();
    sock.write(`POST /run HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: ${size}\r\n\r\n`);
    const chunk = Buffer.alloc(64 * 1024, 'x');
    for (let sent = 0; sent < size && !sock.destroyed; sent += chunk.length) sock.write(chunk);
  });
  assert.match(answer, /^HTTP\/1\.1 413 /, answer.slice(0, 80));
  assert.match(answer, /request body over/);
});

test('POST /run answers 408 for a body that stalls mid-send', async (t) => {
  const { port } = await start(t, { opts: { readBodyTimeoutMs: 50 } });
  const net = require('node:net');
  const answer = await new Promise((resolve, reject) => {
    const sock = net.connect(port, '127.0.0.1');
    let head = '';
    sock.on('data', (c) => { head += c.toString('latin1'); });
    sock.on('error', () => {});
    sock.on('close', () => resolve(head));
    setTimeout(() => { sock.destroy(); reject(new Error('no answer')); }, 5000).unref();
    // Content-Length promises a body that never fully arrives.
    sock.write('POST /run HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n');
    sock.write('{"runId"');
  });
  assert.match(answer, /^HTTP\/1\.1 408 /, answer.slice(0, 80));
  assert.match(answer, /timed out/);
});

test('POST /run answers 503 before the harness is ready and starts nothing', async (t) => {
  let open;
  const gate = new Promise((r) => { open = r; });
  const { port, calls } = await start(t, { ready: () => gate });
  const r = await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  assert.strictEqual(r.status, 503);
  assert.strictEqual(calls.execute.length, 0);
  open();
});

// ---- GET /run ----------------------------------------------------------------------

test('GET /run of an unknown run id answers 404', async (t) => {
  const { port } = await start(t);
  const r = await call(port, 'GET', '/run/nope');
  assert.strictEqual(r.status, 404);
});

// ---- cancel --------------------------------------------------------------------------

test('a cancel answers 202, the run reads failed cancelled, the signal fires and the process stays', async (t) => {
  const h = holdOpen({ honourAbort: true });
  const { port, exits } = await start(t, { execute: h.execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  const c = await call(port, 'POST', '/run/r1/cancel');
  assert.strictEqual(c.status, 202);
  assert.strictEqual(c.body.state, 'failed');
  assert.strictEqual(c.body.reason, 'cancelled');
  assert.strictEqual(h.started[0].signal.aborted, true);
  await sleep(150); // past cancelSettleMs
  assert.deepStrictEqual(exits, []);
  const s = (await call(port, 'GET', '/run/r1')).body;
  assert.deepStrictEqual([s.state, s.reason, s.report], ['failed', 'cancelled', undefined]);
});

test('a harness that settles with a report after a cancel does not undo the cancel', async (t) => {
  let release;
  const execute = (_u, { signal }) => new Promise((resolve) => {
    release = resolve;
    signal.addEventListener('abort', () => resolve({ status: 'succeeded', result: 'late' }));
  });
  const { port, exits } = await start(t, { execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await call(port, 'POST', '/run/r1/cancel');
  await sleep(120);
  assert.strictEqual((await call(port, 'GET', '/run/r1')).body.reason, 'cancelled');
  assert.deepStrictEqual(exits, []);
  assert.ok(release);
});

test('a harness that ignores a cancel: the cancel is answered, then the process exits', async (t) => {
  const h = holdOpen({ honourAbort: false });
  const { port, exits } = await start(t, { execute: h.execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  const c = await call(port, 'POST', '/run/r1/cancel');
  assert.strictEqual(c.status, 202);
  assert.strictEqual(c.body.reason, 'cancelled');
  await until(() => exits.length === 1, 'the exit');
  assert.deepStrictEqual(exits, [1]);
  assert.strictEqual((await call(port, 'GET', '/run/r1')).body.reason, 'cancelled');
});

test('a cancel still costs the process even when the response write never completes', async (t) => {
  const originalEnd = http.ServerResponse.prototype.end;
  http.ServerResponse.prototype.end = function (...args) {
    // Drop any completion callback, as a write a disconnected client never finishes would.
    if (typeof args[args.length - 1] === 'function') args.pop();
    return originalEnd.apply(this, args);
  };
  t.after(() => { http.ServerResponse.prototype.end = originalEnd; });

  const h = holdOpen({ honourAbort: false });
  const { port, exits } = await start(t, { execute: h.execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await call(port, 'POST', '/run/r1/cancel');
  await until(() => exits.length === 1, 'the exit despite a response callback that never fires');
  assert.deepStrictEqual(exits, [1]);
});

test('while a cancelled harness has not stopped, a new run is refused as busy', async (t) => {
  const h = holdOpen({ honourAbort: false });
  const { port } = await start(t, { execute: h.execute, opts: { cancelSettleMs: 5000 } });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await call(port, 'POST', '/run/r1/cancel');
  const r = await call(port, 'POST', '/run', { runId: 'r2', unit: UNIT });
  assert.strictEqual(r.status, 409);
  assert.strictEqual(r.body.runId, 'r1');
});

test('a cancel after completion changes nothing', async (t) => {
  const { port } = await start(t);
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await until(async () => (await call(port, 'GET', '/run/r1')).body.state === 'completed', 'completed');
  const c = await call(port, 'POST', '/run/r1/cancel');
  assert.strictEqual(c.status, 200);
  assert.strictEqual(c.body.state, 'completed');
  assert.strictEqual((await call(port, 'GET', '/run/r1')).body.state, 'completed');
});

test('a cancel of an unknown run changes nothing and answers 404', async (t) => {
  const h = holdOpen({ honourAbort: true });
  const { port, exits } = await start(t, { execute: h.execute });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  const c = await call(port, 'POST', '/run/other/cancel');
  assert.strictEqual(c.status, 404);
  assert.strictEqual((await call(port, 'GET', '/run/r1')).body.state, 'running');
  assert.strictEqual(h.started[0].signal.aborted, false);
  assert.deepStrictEqual(exits, []);
});

// ---- ready and shutdown --------------------------------------------------------------

test('GET /ready is 503 until the harness context is usable, then 200', async (t) => {
  let open;
  const gate = new Promise((r) => { open = r; });
  const { port, host } = await start(t, { ready: () => gate });
  assert.strictEqual((await call(port, 'GET', '/ready')).status, 503);
  open();
  await host.ready;
  assert.strictEqual((await call(port, 'GET', '/ready')).status, 200);
});

test('a harness that cannot become ready ends the process', async (t) => {
  const { exits } = await start(t, { ready: async () => { throw new Error('no context'); } });
  await until(() => exits.length === 1, 'the exit');
  assert.deepStrictEqual(exits, [1]);
});

test('POST /shutdown answers 200, stops the harness and exits 0', async (t) => {
  const { port, exits, calls } = await start(t);
  const r = await call(port, 'POST', '/shutdown');
  assert.strictEqual(r.status, 200);
  await until(() => exits.length === 1, 'the exit');
  assert.deepStrictEqual(exits, [0]);
  assert.strictEqual(calls.shutdown, 1);
});

test('POST /shutdown works for a harness with no shutdown, and aborts a running run', async (t) => {
  const h = holdOpen({ honourAbort: true });
  const { port, exits } = await start(t, { execute: h.execute, noShutdown: true });
  await call(port, 'POST', '/run', { runId: 'r1', unit: UNIT });
  await call(port, 'POST', '/shutdown');
  await until(() => exits.length === 1, 'the exit');
  assert.strictEqual(h.started[0].signal.aborted, true);
  assert.deepStrictEqual(exits, [0]);
});

test('a shutdown still stops the harness and exits even when the response write never completes', async (t) => {
  const originalEnd = http.ServerResponse.prototype.end;
  http.ServerResponse.prototype.end = function (...args) {
    if (typeof args[args.length - 1] === 'function') args.pop();
    return originalEnd.apply(this, args);
  };
  t.after(() => { http.ServerResponse.prototype.end = originalEnd; });

  const { port, exits, calls } = await start(t);
  await call(port, 'POST', '/shutdown');
  await until(() => exits.length === 1, 'the exit despite a response callback that never fires');
  assert.deepStrictEqual(exits, [0]);
  assert.strictEqual(calls.shutdown, 1);
});

test('a harness shutdown that throws still exits 0', async (t) => {
  const exits = [];
  const host = createHost({
    harness: { ready: async () => {}, execute: async () => ({}), shutdown: async () => { throw new Error('x'); } },
    addr: '127.0.0.1:0', exit: (c) => exits.push(c), log: () => {},
  });
  const { port } = await host.listen();
  t.after(() => host.close());
  await call(port, 'POST', '/shutdown');
  await until(() => exits.length === 1, 'the exit');
  assert.deepStrictEqual(exits, [0]);
});

// ---- routing -------------------------------------------------------------------------

test('an unknown path answers 404 and a wrong method 405 with Allow', async (t) => {
  const { port } = await start(t);
  assert.strictEqual((await call(port, 'GET', '/nope')).status, 404);
  assert.strictEqual((await call(port, 'GET', '/run')).status, 405);
  assert.strictEqual((await call(port, 'GET', '/run')).headers.allow, 'POST');
  assert.strictEqual((await call(port, 'POST', '/ready')).status, 405);
  assert.strictEqual((await call(port, 'GET', '/shutdown')).status, 405);
  assert.strictEqual((await call(port, 'POST', '/run/r1')).status, 405);
  assert.strictEqual((await call(port, 'GET', '/run/r1/cancel')).status, 405);
  assert.strictEqual((await call(port, 'GET', '/run/%E0%A4%A')).status, 400);
});

// ---- construction --------------------------------------------------------------------

test('the address is loopback only and defaults to 127.0.0.1:8090', () => {
  assert.strictEqual(DEFAULT_ADDR, '127.0.0.1:8090');
  assert.deepStrictEqual(parseAddr('127.0.0.1:8090'), { host: '127.0.0.1', port: 8090 });
  assert.deepStrictEqual(parseAddr(':9000'), { host: '127.0.0.1', port: 9000 });
  assert.deepStrictEqual(parseAddr('[::1]:9000'), { host: '::1', port: 9000 });
  assert.deepStrictEqual(parseAddr('localhost:1'), { host: 'localhost', port: 1 });
  for (const bad of ['0.0.0.0:8090', '192.0.2.4:8090', '8090', 'x', '', '127.0.0.1:99999']) {
    assert.throws(() => parseAddr(bad), /run API address/, bad);
  }
});

test('createHost refuses a harness without ready and execute', () => {
  assert.throws(() => createHost({}), /harness must provide/);
  assert.throws(() => createHost({ harness: { ready() {} } }), /harness must provide/);
});

test('RUN_API_ADDR is read when no address is given', async (t) => {
  const prev = process.env.RUN_API_ADDR;
  process.env.RUN_API_ADDR = '127.0.0.1:0';
  t.after(() => { if (prev === undefined) delete process.env.RUN_API_ADDR; else process.env.RUN_API_ADDR = prev; });
  const host = createHost({ harness: { ready: async () => {}, execute: async () => ({}) }, log: () => {} });
  const { host: h } = await host.listen();
  t.after(() => host.close());
  assert.strictEqual(h, '127.0.0.1');
});

test('the cancel settle default is the one shared 5000 ms', () => {
  assert.strictEqual(DEFAULT_CANCEL_SETTLE_MS, 5000);
});
