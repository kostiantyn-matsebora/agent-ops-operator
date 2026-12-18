// cd runtimes/claude && node --test *.test.js
//
// The harness behind the runtime-host library, driven in-process: the real
// host (runtimes/host/node) on a kernel-chosen loopback port, the real
// harness, and a SCRIPTED fake query() substituted via __setQueryForTest —
// the real SDK is never require()'d. Covers what the library hands a harness:
// ready(), execute(unit, { signal }) with its report, the cancel as an abort
// of the signal, and shutdown().
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const tmp = (prefix) => fs.mkdtempSync(path.join(os.tmpdir(), prefix));
process.env.HOME = tmp('agentops-harness-home-');
process.env.WORKSPACE = tmp('agentops-harness-ws-');
process.env.MCP_CONFIG = path.join(tmp('agentops-harness-mcp-'), 'absent-mcp.json');

const {
  createHarness, loadHost, raceCancel, __setQueryForTest, __getLiveSessionForTest, __resetLiveSessionForTest,
} = require('./runtime');

const resultEvent = (sessionId, text) => ({
  type: 'result', subtype: 'success', num_turns: 1, duration_ms: 5, result: text, is_error: false, session_id: sessionId,
});

// scriptedQuery answers each pushed prompt with the next scripted turn; a turn
// of `null` never answers (the model is "thinking" until closed).
function scriptedQuery(turns) {
  const sessions = [];
  let nextTurn = 0; // one script across sessions: a re-opened session continues it
  function fakeQuery({ prompt } = {}) {
    const session = { closed: false, interrupted: false };
    sessions.push(session);
    const pending = [];
    let wake = null;
    const feed = (async () => {
      // eslint-disable-next-line no-unused-vars
      for await (const _msg of prompt) {
        const script = turns[nextTurn++];
        if (script === null) continue;
        pending.push(...script);
        if (wake) { wake(); wake = null; }
      }
    })();
    feed.catch(() => {});
    return {
      async next() {
        while (!pending.length) {
          if (session.closed) return { value: undefined, done: true };
          await new Promise((r) => { wake = r; }); // eslint-disable-line no-await-in-loop
        }
        return { value: pending.shift(), done: false };
      },
      close() { session.closed = true; if (wake) { wake(); wake = null; } },
      async interrupt() { session.interrupted = true; },
    };
  }
  fakeQuery.sessions = sessions;
  return fakeQuery;
}

async function withHost(t, fakeQuery) {
  __resetLiveSessionForTest();
  __setQueryForTest(fakeQuery);
  const harness = createHarness();
  const host = loadHost().createHost({ harness, addr: '127.0.0.1:0', exit: () => {}, log: () => {} });
  const { port } = await host.listen();
  await host.ready;
  t.after(async () => { await host.close(); __resetLiveSessionForTest(); });
  return { port, harness };
}

const post = (port, p, body) => fetch(`http://127.0.0.1:${port}${p}`, {
  method: 'POST', headers: { 'Content-Type': 'application/json' }, body: body ? JSON.stringify(body) : undefined,
});

async function awaitRun(port, runId) {
  for (let i = 0; i < 400; i++) {
    const body = await (await fetch(`http://127.0.0.1:${port}/run/${runId}`)).json();
    if (body.state !== 'running') return body;
    await new Promise((r) => setTimeout(r, 25));
  }
  throw new Error('run never settled');
}

test('a unit through the host runs on the live session and its report carries the handle under both names', async (t) => {
  const q = scriptedQuery([[resultEvent('sess-h', 'answer')]]);
  const { port } = await withHost(t, q);
  assert.strictEqual((await post(port, '/run', { runId: 'r1', unit: { runId: 'r1', promptText: 'hi' } })).status, 202);
  const status = await awaitRun(port, 'r1');
  assert.strictEqual(status.state, 'completed');
  assert.deepStrictEqual(status.report, {
    runId: 'r1', status: 'succeeded', result: 'answer', continuity: 'new', runtimeContextId: 'sess-h', sessionId: 'sess-h',
  });
});

test('one vendor session is held open across two units', async (t) => {
  const q = scriptedQuery([[resultEvent('sess-h', 'one')], [resultEvent('sess-h', 'two')]]);
  const { port } = await withHost(t, q);
  await post(port, '/run', { runId: 'a', unit: { runId: 'a', promptText: 'first' } });
  await awaitRun(port, 'a');
  await post(port, '/run', { runId: 'b', unit: { runId: 'b', promptText: 'second' } });
  assert.strictEqual((await awaitRun(port, 'b')).report.result, 'two');
  assert.strictEqual(q.sessions.length, 1, 'the second unit reused the session');
});

test('the host trims what the harness returns: result is bounded by the library, not the runtime', async (t) => {
  const q = scriptedQuery([[resultEvent('sess-h', 'x'.repeat(2500))]]);
  const { port } = await withHost(t, q);
  await post(port, '/run', { runId: 'big', unit: { runId: 'big', promptText: 'hi' } });
  const { report } = await awaitRun(port, 'big');
  assert.strictEqual(Buffer.byteLength(report.result), 2000);
});

test('a cancel mid-turn aborts the signal: the run ends cancelled and the live session is closed', async (t) => {
  const q = scriptedQuery([null, [resultEvent('sess-h', 'after cancel')]]);
  const { port } = await withHost(t, q);
  await post(port, '/run', { runId: 'slow', unit: { runId: 'slow', promptText: 'think forever' } });
  for (let i = 0; i < 200 && !q.sessions.length; i++) await new Promise((r) => setTimeout(r, 10));
  assert.ok(__getLiveSessionForTest(), 'a session is open and mid-turn');

  assert.strictEqual((await post(port, '/run/slow/cancel')).status, 202);
  const status = await awaitRun(port, 'slow');
  assert.strictEqual(status.state, 'failed');
  assert.strictEqual(status.reason, 'cancelled');
  assert.strictEqual(q.sessions[0].closed, true, 'the SDK query was closed');
  assert.strictEqual(__getLiveSessionForTest(), null);

  // The next unit opens a fresh session, as after any teardown.
  for (let i = 0; i < 100; i++) {
    const r = await post(port, '/run', { runId: 'next', unit: { runId: 'next', promptText: 'again' } });
    if (r.status === 202) break;
    await new Promise((res) => setTimeout(res, 20)); // 409 until the cancelled run settles
  }
  assert.strictEqual((await awaitRun(port, 'next')).report.result, 'after cancel');
  assert.strictEqual(q.sessions.length, 2);
});

test('a signal aborted before the turn starts cancels it without waiting on the SDK', async (t) => {
  const q = scriptedQuery([null]);
  await withHost(t, q);
  const harness = createHarness();
  const report = await harness.execute({ runId: 'pre', promptText: 'hi' }, { signal: AbortSignal.abort() });
  assert.strictEqual(report.status, 'failed');
  assert.match(report.result, /cancelled/);
  assert.strictEqual(__getLiveSessionForTest(), null);
});

test('shutdown() closes the live session', async (t) => {
  const q = scriptedQuery([[resultEvent('sess-h', 'ok')]]);
  const { port, harness } = await withHost(t, q);
  await post(port, '/run', { runId: 's', unit: { runId: 's', promptText: 'hi' } });
  await awaitRun(port, 's');
  assert.ok(__getLiveSessionForTest());
  await harness.shutdown();
  assert.strictEqual(q.sessions[0].closed, true);
  assert.strictEqual(__getLiveSessionForTest(), null);
});

test('raceCancel passes the turn through untouched with no signal, and swallows a late rejection after a cancel', async () => {
  assert.strictEqual(await raceCancel(Promise.resolve('turn'), undefined), 'turn');
  const controller = new AbortController();
  const lateFailure = new Promise((_, reject) => setTimeout(() => reject(new Error('late')), 30));
  const raced = raceCancel(lateFailure, controller.signal);
  controller.abort();
  assert.deepStrictEqual(await raced, { cancelled: true });
  await new Promise((r) => setTimeout(r, 60)); // an unhandled rejection would fail the process here
});
