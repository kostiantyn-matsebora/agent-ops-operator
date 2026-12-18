// cd runtime-copilot && node --test
//
// runtime.js starts its run API server, installs real process signal handlers,
// and exits the process when the credential is unset — all guarded on
// `require.main === module` (see runtime.js) so this suite can `require()`
// the module for its pure/subprocess-driving pieces without any of that
// firing. `getClient`/`checkInventory`/`runCopilot` load the real SDK lazily
// inside `getClient()` and are deliberately never exercised here — a test
// suite that needs the real Copilot SDK to run is a test suite that does not
// run. `attempt` and `resolveContinuity` take the SDK CLIENT as a plain
// parameter rather than reaching for `getClient()` themselves, so they are
// exercised below against a fake client object instead.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

process.env.COPILOT_GITHUB_TOKEN = 'test-token';
const HOME = tmp('agentops-copilot-home-');
process.env.HOME = HOME; // controls COPILOT_HOME/SESSIONS_DIR
process.env.WORKSPACE = tmp('agentops-copilot-workspace-');

const {
  onEvent, resolvePrompt,
  contextIdOf, sessionConfig, finish, resolveContinuity, attempt, WORKSPACE, SESSIONS_DIR,
  createHarness, toReport, runUnit, loadHost, sendOrCancel,
} = require('./runtime');

// fakeSession/fakeClient stand in for the real Copilot SDK — attempt() takes
// the client as a plain parameter rather than reaching for getClient() itself,
// which is exactly what makes it exercisable here without the real SDK.
function fakeSession(content, { onError } = {}) {
  return {
    on: () => () => {},
    sendAndWait: onError ? async () => { throw onError; } : async () => ({ data: { content } }),
    disconnect: async () => {},
  };
}
function fakeClient({ createSession, resumeSession } = {}) {
  return {
    createSession: createSession || (async () => fakeSession('')),
    resumeSession: resumeSession || (async () => fakeSession('')),
  };
}

// ---- onEvent: every transcript branch -----------------------------------------

function state() {
  return { lastText: '', toolNames: new Map(), toolCalls: 0, errors: [], turns: 0 };
}

test('onEvent ignores session.start and session.resume', () => {
  const s = state();
  onEvent({ type: 'session.start' }, s);
  onEvent({ type: 'session.resume' }, s);
  assert.deepStrictEqual(s, state());
});

test('onEvent records assistant.message text', () => {
  const s = state();
  onEvent({ type: 'assistant.message', data: { content: 'hello' } }, s);
  assert.strictEqual(s.lastText, 'hello');
});

test('onEvent tracks a tool call by id and truncates a long argument blob', () => {
  const s = state();
  onEvent({ type: 'tool.execution_start', data: { toolName: 'Read', toolCallId: 'c1', arguments: { path: 'x'.repeat(300) } } }, s);
  assert.strictEqual(s.toolCalls, 1);
  assert.strictEqual(s.toolNames.get('c1'), 'Read');
});

test('onEvent records a failed tool execution against its remembered name', () => {
  const s = state();
  s.toolNames.set('c1', 'Read');
  onEvent({ type: 'tool.execution_complete', data: { toolCallId: 'c1', success: false, error: { message: 'boom' } } }, s);
  // No throw is the assertion — the write path is stdout, not state.
});

test('onEvent appends a session.error message', () => {
  const s = state();
  onEvent({ type: 'session.error', data: { message: 'bad session' } }, s);
  assert.deepStrictEqual(s.errors, ['bad session']);
});

test('onEvent counts assistant.usage as a turn', () => {
  const s = state();
  onEvent({ type: 'assistant.usage' }, s);
  assert.strictEqual(s.turns, 1);
});

test('onEvent ignores an event type it does not know', () => {
  const s = state();
  onEvent({ type: 'something.unrecognised' }, s);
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
  const out = resolvePrompt({ promptFile: '../../etc/passwd' });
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

// ---- sessionConfig ----------------------------------------------------------------

test('sessionConfig always states an explicit tool allowlist, even empty', () => {
  const grant = { available: [], shell: [], builtins: [], mcpTools: new Set() };
  const cfg = sessionConfig({}, grant, { servers: {} }, []);
  assert.deepStrictEqual(cfg.availableTools, []);
  assert.strictEqual(cfg.enableConfigDiscovery, false);
});

test("sessionConfig's onPermissionRequest approves a granted read and denies a refused one, recording the denial", () => {
  const grant = { available: [], shell: [], builtins: ['Read'], mcpTools: new Set() };
  const denials = [];
  const cfg = sessionConfig({}, grant, { servers: {} }, denials);
  const approved = cfg.onPermissionRequest({ kind: 'read', path: 'a.txt' });
  assert.deepStrictEqual(approved, { kind: 'approve-once' });
  const denied = cfg.onPermissionRequest({ kind: 'write', fileName: 'a.txt' });
  assert.strictEqual(denied.kind, 'reject');
  assert.strictEqual(denials.length, 1);
});

test('sessionConfig appends systemMessage only when the unit carries one', () => {
  const grant = { available: [], shell: [], builtins: [], mcpTools: new Set() };
  const withPrompt = sessionConfig({ systemPrompt: 'be terse' }, grant, { servers: {} }, []);
  assert.deepStrictEqual(withPrompt.systemMessage, { mode: 'append', content: 'be terse' });
  const without = sessionConfig({}, grant, { servers: {} }, []);
  assert.strictEqual('systemMessage' in without, false);
});

// ---- finish -----------------------------------------------------------------------

test('finish drops the internal openError field and attaches continuity', () => {
  const out = finish({ status: 'succeeded', result: 'ok', openError: 'internal' }, { resumed: true });
  assert.deepStrictEqual(out, { status: 'succeeded', result: 'ok', continuity: { resumed: true } });
  assert.ok(!('openError' in out));
});

// ---- attempt(): brief extraction (P1) and exitCode omission (P6) -----------

test('attempt extracts the <brief> block into its own field and removes it from result', async () => {
  const c = fakeClient({ createSession: async () => fakeSession('All done.\n\n<brief>\nFixed the restart loop\n</brief>') });
  const out = await attempt(c, {}, {}, 'do it');
  assert.strictEqual(out.brief, 'Fixed the restart loop');
  assert.ok(!out.result.includes('<brief>'), 'the tag must not survive into result');
  assert.ok(!out.result.includes('Fixed the restart loop'), 'the brief text must not be duplicated in result');
  assert.strictEqual(out.result.trim(), 'All done.');
  assert.strictEqual(out.exitCode, 0, 'a run that actually executed still reports its outcome');
});

test('attempt reports no brief field when the agent writes none', async () => {
  const c = fakeClient({ createSession: async () => fakeSession('just an ordinary answer') });
  const out = await attempt(c, {}, {}, 'do it');
  assert.strictEqual('brief' in out, false);
  assert.strictEqual(out.result, 'just an ordinary answer');
});

test('attempt reports no exitCode when the session never opens — no process ever ran', async () => {
  const c = fakeClient({ createSession: async () => { throw new Error('auth failed'); } });
  const out = await attempt(c, {}, {}, 'do it');
  assert.strictEqual(out.status, 'failed');
  assert.strictEqual('exitCode' in out, false);
  assert.match(out.openError, /auth failed/);
});

test('attempt reports no exitCode when a resume cannot open the session either', async () => {
  const c = fakeClient({ resumeSession: async () => { throw new Error('session not found'); } });
  const out = await attempt(c, { runtimeContextId: 'ctx-1' }, {}, 'do it');
  assert.strictEqual('exitCode' in out, false);
  assert.strictEqual(out.openError, 'session not found');
});

test('attempt reports exitCode 1 (not omitted) when the session opened but the run itself failed', async () => {
  const c = fakeClient({ createSession: async () => fakeSession('', { onError: new Error('model call failed') }) });
  const out = await attempt(c, {}, {}, 'do it');
  assert.strictEqual(out.status, 'failed');
  assert.strictEqual(out.exitCode, 1, 'a session that opened and ran has a real outcome to report');
});

// ---- resolveContinuity: P2/P3 — any resume failure re-checks, unreadable ----
// ---- counts as present, a failed retry is never reported `continued` -------

const noSleep = { delays: [0, 0, 0], sleep: async () => {} };

function markPresent(id) {
  fs.mkdirSync(path.join(SESSIONS_DIR, id), { recursive: true });
}

test('resolveContinuity reports continued straight away when the first attempt opened fine', async () => {
  const first = { status: 'succeeded', result: 'ok', sessionId: 'present-1' };
  const out = await resolveContinuity('present-1', first, () => { throw new Error('must not retry'); }, noSleep);
  assert.strictEqual(out.continuity, 'continued');
  assert.strictEqual(out.result, 'ok');
});

test('a resume failure whose text does NOT say "session not found" still triggers the re-check, not an immediate continued claim', async () => {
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
  const first = { status: 'failed', openError: 'session not found', result: 'x' };
  const retry = () => { retries++; return { status: 'succeeded', result: 'recovered', sessionId: 'unreadable-id' }; };
  const opts = { ...noSleep, probe: async () => { throw Object.assign(new Error('EIO'), { code: 'EIO' }); } };
  const out = await resolveContinuity('unreadable-id', first, retry, opts);
  assert.strictEqual(retries, 1);
  assert.strictEqual(out.continuity, 'continued');
});

test('a failed retry is never reported as continued', async () => {
  const id = 'present-but-retry-fails';
  markPresent(id);
  const first = { status: 'failed', openError: 'session not found', result: 'x' };
  const retry = () => ({ status: 'failed', openError: 'still cannot open it', result: 'y' });
  const out = await resolveContinuity(id, first, retry, noSleep);
  assert.strictEqual('continuity' in out, false, 'no continuity claim is made for a retry that also failed');
  assert.match(out.result, /resume: still cannot open it/);
  assert.ok(!('openError' in out), 'the internal field never reaches the report');
});

test('a confirmed absence reports unavailable with no exitCode (no process ever ran)', async () => {
  const first = { status: 'failed', openError: 'session not found', result: 'x' };
  const out = await resolveContinuity('genuinely-gone-id', first, () => { throw new Error('must not retry'); }, noSleep);
  assert.strictEqual(out.continuity, 'unavailable');
  assert.strictEqual('exitCode' in out, false);
  assert.match(out.continuityReason, /could not be reached/);
});

test('onEvent feeds the run report as the transcript is written', () => {
  const { newCallRecorder } = require('./report');
  const s = { lastText: '', toolCalls: 0, turns: 0, errors: [], toolNames: new Map(), calls: newCallRecorder() };
  onEvent({ type: 'assistant.usage', data: { model: 'gpt-5', inputTokens: 10 } }, s);
  onEvent({ type: 'tool.execution_start', data: { toolName: 'bash', toolCallId: 'c1', arguments: { command: 'ls' } } }, s);
  assert.deepStrictEqual(s.calls.report(), { turns: [{ model: 'gpt-5', tokensIn: 10 }], toolCalls: [{ tool: 'Bash' }] });
  assert.strictEqual(s.turns, 1);
  assert.strictEqual(s.toolCalls, 1);
});

// ---- sendOrCancel: the host's cancel stops the session ---------------------------

test('sendOrCancel gives sendAndWait no 60s default: it passes the largest timer delay', async () => {
  let seen;
  const session = { sendAndWait: async (_o, timeout) => { seen = timeout; return { data: { content: 'x' } }; }, abort: async () => {} };
  await sendOrCancel(session, 'hi', new AbortController().signal);
  assert.strictEqual(seen, 2 ** 31 - 1);
  seen = undefined;
  await sendOrCancel(session, 'hi', undefined);
  assert.strictEqual(seen, 2 ** 31 - 1);
});

test('an abort stops the session and the run settles even if the SDK never answers', async () => {
  let aborted = 0;
  const session = { sendAndWait: () => new Promise(() => {}), abort: async () => { aborted++; } };
  const ac = new AbortController();
  const p = sendOrCancel(session, 'hi', ac.signal);
  ac.abort();
  await assert.rejects(p, /cancelled/);
  assert.strictEqual(aborted, 1);
});

test('an already-aborted signal sends nothing', async () => {
  let sent = 0;
  const session = { sendAndWait: async () => { sent++; }, abort: async () => {} };
  const ac = new AbortController();
  ac.abort();
  await assert.rejects(sendOrCancel(session, 'hi', ac.signal), /cancelled/);
  assert.strictEqual(sent, 0);
});

test('attempt reports a cancelled run as failed, exitCode 1, and disconnects the session', async () => {
  let disconnected = false;
  const session = { on: () => () => {}, sendAndWait: () => new Promise(() => {}), abort: async () => {}, disconnect: async () => { disconnected = true; } };
  const ac = new AbortController();
  const p = attempt(fakeClient({ createSession: async () => session }), {}, {}, 'do it', [], ac.signal);
  await new Promise((r) => setImmediate(r));
  ac.abort();
  const out = await p;
  assert.strictEqual(out.status, 'failed');
  assert.strictEqual(out.exitCode, 1);
  assert.match(out.result, /cancelled/);
  assert.ok(disconnected);
});

// ---- the harness behind the runtime-host library ----------------------------------
// The poll loop, the idle TTL, the run timeout and the /work/done posting
// (pollNextUnit, reportDone, runLoop) moved to the input-consumer container,
// so their tests went with them. What stays here is what this runtime still owns.

test('toReport names the context handle under both names for one release and renames nothing else', () => {
  assert.deepStrictEqual(
    toReport({ status: 'succeeded', exitCode: 0, sessionId: 'sid-1', result: 'ok', continuity: 'new' }),
    { status: 'succeeded', exitCode: 0, result: 'ok', continuity: 'new', runtimeContextId: 'sid-1', sessionId: 'sid-1' },
  );
});

test('toReport omits the handle when the run reported none', () => {
  assert.deepStrictEqual(toReport({ status: 'failed', result: 'x' }), { status: 'failed', result: 'x' });
  const r = toReport({ status: 'failed', sessionId: null });
  assert.ok(!('runtimeContextId' in r) && !('sessionId' in r));
});

test('the harness is ready once its state directory exists', async () => {
  await createHarness().ready();
  assert.ok(fs.statSync(SESSIONS_DIR).isDirectory());
});

test('shutdown with no client started is a no-op', async () => {
  await assert.doesNotReject(createHarness().shutdown());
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
