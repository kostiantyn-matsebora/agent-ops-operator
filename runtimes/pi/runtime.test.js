// cd runtimes/pi && node --test
//
// runtime.js starts its run API server, installs real process signal handlers,
// and exits the process when the credential/model are unset — all guarded on
// `require.main === module` (see runtime.js, and runtime.mainentry.test.js)
// so this suite can `require()` the module for its pure, SDK-free pieces.
// `getSdk()`/`getModelContext()`/`runPi()` load the real pi SDK lazily and
// are exercised separately in runtime.live.test.js, against a real session
// and a local fake OpenAI-compatible provider — not here.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

process.env.PI_API_KEY = 'test-key';
process.env.PI_MODEL = 'fake-model';
const HOME = tmp('agentops-pi-home-');
process.env.HOME = HOME; // controls PI_AGENT_DIR/SESSIONS_ROOT
process.env.WORKSPACE = tmp('agentops-pi-workspace-');

const {
  onEvent, resolvePrompt, enforceTurnLimit, turnLimitResult,
  contextIdOf, finish, resolveContinuity, extractBrief, WORKSPACE, SESSIONS_ROOT,
  createHarness, toReport, runUnit, loadHost, modelEntry, lengthStopMessage, positiveInt,
} = require('./runtime');

// ---- onEvent: every transcript branch -----------------------------------------

function state() {
  return { lastText: '', toolCalls: 0, turns: 0, errors: [] };
}

test('onEvent records turn_end text content and counts a turn', () => {
  const s = state();
  onEvent({ type: 'turn_end', message: { stopReason: 'stop', content: [{ type: 'text', text: 'hello' }] } }, s);
  assert.strictEqual(s.lastText, 'hello');
  assert.strictEqual(s.turns, 1);
});

test('onEvent records a turn_end error rather than text', () => {
  const s = state();
  onEvent({ type: 'turn_end', message: { stopReason: 'error', errorMessage: 'boom' } }, s);
  assert.deepStrictEqual(s.errors, ['boom']);
  assert.strictEqual(s.lastText, '');
  assert.strictEqual(s.turns, 1);
});

test('modelEntry carries the declared limits, and stays bare when none is set', () => {
  assert.deepStrictEqual(modelEntry('m', 0, 0), { id: 'm' });
  assert.deepStrictEqual(modelEntry('m', 1000000, 64000), { id: 'm', contextWindow: 1000000, maxTokens: 64000 });
  assert.deepStrictEqual(modelEntry('m', 200000, 0), { id: 'm', contextWindow: 200000 });
});

test('positiveInt reads only a positive integer', () => {
  assert.strictEqual(positiveInt('200000'), 200000);
  for (const v of ['', undefined, '0', '-5', 'abc']) assert.strictEqual(positiveInt(v), 0);
});

test('a length stop with no text is recorded and named with the token counts', () => {
  const s = state();
  onEvent({ type: 'turn_end', message: { stopReason: 'length', content: [], usage: { input: 100, cacheRead: 50, cacheWrite: 10, output: 1 } } }, s);
  assert.ok(s.lengthStop);
  const msg = lengthStopMessage(s.lengthStop);
  assert.match(msg, /token limit/);
  assert.match(msg, /160 input tokens, 1 output tokens/);
  onEvent({ type: 'turn_end', message: { stopReason: 'stop', content: [{ type: 'text', text: 'ok' }] } }, s);
  assert.strictEqual(s.lengthStop, null);
});

test('onEvent tracks a tool call start and completion', () => {
  const s = state();
  onEvent({ type: 'tool_execution_start', toolCallId: 'c1', toolName: 'read', args: { path: 'x'.repeat(300) } }, s);
  assert.strictEqual(s.toolCalls, 1);
  onEvent({ type: 'tool_execution_end', toolCallId: 'c1', toolName: 'read', result: 'ok', isError: false }, s);
  // No throw is the assertion for the completion branch — the write path is
  // stdout, not state, matching every other runtime's onEvent shape.
});

test('onEvent ignores an event type it does not know', () => {
  const s = state();
  onEvent({ type: 'agent_start' }, s);
  assert.deepStrictEqual(s, state());
});

test('onEvent swallows a throw from a malformed event rather than taking the run down', () => {
  const s = state();
  assert.doesNotThrow(() => onEvent(null, s));
});

// ---- resolvePrompt --------------------------------------------------------------

test('resolvePrompt returns promptText verbatim when set', () => {
  assert.deepStrictEqual(resolvePrompt({ promptText: 'do the thing' }), { prompt: 'do the thing' });
});

test('resolvePrompt reads promptFile and substitutes promptVars', () => {
  fs.mkdirSync(WORKSPACE, { recursive: true });
  fs.writeFileSync(path.join(WORKSPACE, 'p.txt'), 'hello {{name}}');
  const out = resolvePrompt({ promptFile: 'p.txt', promptVars: { name: 'world' } });
  assert.deepStrictEqual(out, { prompt: 'hello world' });
});

test('resolvePrompt fails closed when promptFile escapes the workspace', () => {
  const out = resolvePrompt({ promptFile: '../../../etc/passwd' });
  assert.match(out.error, /prompt read/);
});

test('resolvePrompt reports an empty prompt when neither field is set', () => {
  assert.deepStrictEqual(resolvePrompt({}), { error: 'empty prompt' });
});

// ---- contextIdOf ------------------------------------------------------------------

test('contextIdOf prefers runtimeContextId over the retired resumeSessionId', () => {
  assert.strictEqual(contextIdOf({ runtimeContextId: 'new-id', resumeSessionId: 'old-id' }), 'new-id');
});

test('contextIdOf falls back to resumeSessionId for one release', () => {
  assert.strictEqual(contextIdOf({ resumeSessionId: 'old-id' }), 'old-id');
});

test('contextIdOf is empty when the work unit carries neither', () => {
  assert.strictEqual(contextIdOf({}), '');
});

// ---- extractBrief -----------------------------------------------------------------

test('extractBrief pulls the <brief> block out and never duplicates it into text', () => {
  const out = extractBrief('All done.\n\n<brief>\nFixed the restart loop\n</brief>');
  assert.strictEqual(out.brief, 'Fixed the restart loop');
  assert.strictEqual(out.text, 'All done.');
});

test('extractBrief reports an empty brief when the agent writes none', () => {
  const out = extractBrief('just an ordinary answer');
  assert.strictEqual(out.brief, '');
  assert.strictEqual(out.text, 'just an ordinary answer');
});

// ---- finish -----------------------------------------------------------------------

test('finish drops the internal openError field and attaches continuity', () => {
  const out = finish({ status: 'succeeded', result: 'ok', openError: 'internal' }, 'continued');
  assert.deepStrictEqual(out, { status: 'succeeded', result: 'ok', continuity: 'continued' });
  assert.ok(!('openError' in out));
});

// ---- resolveContinuity: 2.8a — any resume failure re-checks, unreadable -----
// ---- counts as present, a failed retry is never reported `continued` -------

const noSleep = { delays: [0, 0, 0], sleep: async () => {} };

function markPresent(id) {
  fs.mkdirSync(path.join(SESSIONS_ROOT, id), { recursive: true });
}

test('resolveContinuity reports continued straight away when the first attempt opened fine', async () => {
  const first = { status: 'succeeded', result: 'ok', sessionId: 'present-1' };
  const out = await resolveContinuity('present-1', first, () => { throw new Error('must not retry'); }, noSleep);
  assert.strictEqual(out.continuity, 'continued');
  assert.strictEqual(out.result, 'ok');
});

test('a resume failure whose text does NOT say "not found" still triggers the re-check, not an immediate continued claim', async () => {
  const id = 'weird-error-id';
  markPresent(id);
  let retries = 0;
  const first = { status: 'failed', openError: 'ECONNRESET: the vendor transport dropped', result: 'x' };
  const retry = () => { retries++; return { status: 'succeeded', result: 'recovered', sessionId: id }; };
  const out = await resolveContinuity(id, first, retry, noSleep);
  assert.strictEqual(retries, 1, 'any open failure re-checks and retries, not only one naming the session missing');
  assert.strictEqual(out.continuity, 'continued');
  assert.strictEqual(out.result, 'recovered');
});

test('an unreadable store counts as PRESENT, not absence, so it retries rather than failing as lost', async () => {
  let retries = 0;
  const first = { status: 'failed', openError: 'no pi session file found', result: 'x' };
  const retry = () => { retries++; return { status: 'succeeded', result: 'recovered', sessionId: 'unreadable-id' }; };
  const opts = { ...noSleep, probe: async () => { throw Object.assign(new Error('EIO'), { code: 'EIO' }); } };
  const out = await resolveContinuity('unreadable-id', first, retry, opts);
  assert.strictEqual(retries, 1);
  assert.strictEqual(out.continuity, 'continued');
});

test('a failed retry is never reported as continued', async () => {
  const id = 'present-but-retry-fails';
  markPresent(id);
  const first = { status: 'failed', openError: 'no pi session file found', result: 'x' };
  const retry = () => ({ status: 'failed', openError: 'still cannot open it', result: 'y' });
  const out = await resolveContinuity(id, first, retry, noSleep);
  assert.strictEqual('continuity' in out, false, 'no continuity claim is made for a retry that also failed');
  assert.match(out.result, /resume: still cannot open it/);
  assert.ok(!('openError' in out), 'the internal field never reaches the report');
});

test('a confirmed absence reports unavailable with no exitCode (no process ever ran)', async () => {
  const first = { status: 'failed', openError: 'no pi session file found', result: 'x' };
  const out = await resolveContinuity('genuinely-gone-id', first, () => { throw new Error('must not retry'); }, noSleep);
  assert.strictEqual(out.continuity, 'unavailable');
  assert.strictEqual('exitCode' in out, false);
  assert.match(out.continuityReason, /could not be reached/);
});

// ---- the harness behind the runtime-host library -------------------------------
// The poll loop, the idle TTL, the run timeout and the /work/done posting
// (pollNextUnit, reportDone, runLoop) moved to the input-consumer container,
// so their tests went with them. What stays here is what this runtime still owns.

test('toReport names the context handle runtimeContextId and renames nothing else', () => {
  assert.deepStrictEqual(
    toReport({ status: 'succeeded', exitCode: 0, sessionId: 'sid-1', result: 'ok', continuity: 'new' }),
    { status: 'succeeded', exitCode: 0, result: 'ok', continuity: 'new', runtimeContextId: 'sid-1' },
  );
});

test('toReport omits runtimeContextId when the run reported no handle', () => {
  assert.deepStrictEqual(toReport({ status: 'failed', result: 'x' }), { status: 'failed', result: 'x' });
  assert.ok(!('runtimeContextId' in toReport({ status: 'failed', sessionId: null })));
});

test('the harness is ready once its state directory exists', async () => {
  await createHarness().ready();
  assert.ok(fs.statSync(SESSIONS_ROOT).isDirectory());
});

test('execute returns a failed report for an unusable unit, with no SDK involved', async () => {
  const report = await createHarness().execute({ runId: 'r-empty' }, { signal: new AbortController().signal });
  assert.strictEqual(report.status, 'failed');
  assert.match(report.result, /empty prompt/);
});

test('runUnit fails the run with a reason when the unit throws, instead of rejecting', async () => {
  const out = await runUnit({ runId: 'r-throw', promptText: 'hi', get agentFile() { throw new Error('boom'); } });
  assert.strictEqual(out.status, 'failed');
  assert.match(out.result, /run failed: boom/);
});

test('the harness serves through the library: a unit runs, its report is trimmed once, and shutdown exits 0', async () => {
  const { createHost } = loadHost();
  const exits = [];
  const host = createHost({ harness: createHarness(), addr: '127.0.0.1:0', exit: (c) => exits.push(c), log: () => {} });
  const { port } = await host.listen();
  const call = async (method, p, body) => {
    const r = await fetch(`http://127.0.0.1:${port}${p}`, { method, body: body && JSON.stringify(body) });
    return { status: r.status, body: await r.json() };
  };
  try {
    await host.ready;
    assert.strictEqual((await call('GET', '/ready')).status, 200);
    assert.strictEqual((await call('POST', '/run', { runId: 'r-lib', unit: { runId: 'r-lib' } })).status, 202);
    let s;
    for (let i = 0; i < 200 && (s = await call('GET', '/run/r-lib')).body.state === 'running'; i++) {
      await new Promise((r) => setTimeout(r, 10));
    }
    assert.strictEqual(s.body.state, 'completed');
    assert.strictEqual(s.body.report.runId, 'r-lib');
    assert.strictEqual(s.body.report.status, 'failed');
    assert.strictEqual((await call('POST', '/shutdown')).status, 200);
    for (let i = 0; i < 200 && !exits.length; i++) await new Promise((r) => setTimeout(r, 10));
    assert.deepStrictEqual(exits, [0]);
  } finally {
    await host.close();
  }
});

// ---- the manager's turn limit ----------------------------------------------------

const turnEnd = (stopReason, text) => ({ type: 'turn_end', message: { stopReason, content: text ? [{ type: 'text', text }] : [] } });

test('a run that still wants tools at its turn limit is aborted once', async () => {
  let aborts = 0;
  const s = { lastText: '', turns: 0, errors: [], toolCalls: 0, turnLimit: 2, limitHit: false, abort: () => { aborts++; } };
  onEvent(turnEnd('toolUse', 'looking'), s);
  assert.strictEqual(s.limitHit, false, 'below the limit nothing stops');
  onEvent(turnEnd('toolUse', 'still looking'), s);
  onEvent(turnEnd('toolUse', 'more'), s);
  await new Promise((r) => setImmediate(r));
  assert.strictEqual(s.limitHit, true);
  assert.strictEqual(aborts, 1, 'the abort fires once, not per later turn');
});

test('a run that answers on its limit turn is left as a success', async () => {
  let aborts = 0;
  const s = { lastText: '', turns: 0, errors: [], toolCalls: 0, turnLimit: 1, limitHit: false, abort: () => { aborts++; } };
  onEvent(turnEnd('stop', 'done'), s);
  await new Promise((r) => setImmediate(r));
  assert.strictEqual(s.limitHit, false);
  assert.strictEqual(aborts, 0);
});

test('no turn limit means no enforcement, whatever maxTurns asked', async () => {
  let aborts = 0;
  const s = { lastText: '', turns: 0, errors: [], toolCalls: 0, turnLimit: 0, limitHit: false, abort: () => { aborts++; } };
  for (let i = 0; i < 50; i++) onEvent(turnEnd('toolUse', 'x'), s);
  await new Promise((r) => setImmediate(r));
  assert.strictEqual(aborts, 0);
});

test('an abort that throws does not take the run down', async () => {
  const s = { lastText: '', turns: 0, errors: [], toolCalls: 0, turnLimit: 1, limitHit: false, abort: () => { throw new Error('gone'); } };
  assert.doesNotThrow(() => enforceTurnLimit({ ...s, turns: 1 }, { stopReason: 'toolUse' }));
  await new Promise((r) => setImmediate(r));
});

test('turnLimitResult says why the run stopped and keeps what the agent had', () => {
  const out = turnLimitResult({ turns: 3, turnLimit: 3, lastText: 'partial finding' });
  assert.match(out, /Stopped at the limit of 3 turns for one task/);
  assert.match(out, /partial finding/);
  assert.doesNotMatch(turnLimitResult({ turns: 1, turnLimit: 1, lastText: '' }), /so far/);
});
