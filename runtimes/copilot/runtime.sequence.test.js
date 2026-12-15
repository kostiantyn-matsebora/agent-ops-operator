// cd runtimes/copilot && node --test
//
// A conversation's runtime must see its OWN earlier context on EVERY unit —
// including a unit framed as a TASK (a Coordinator member's result arrives as
// one). The manager sends `runtimeContextId` (and the retired `resumeSessionId`)
// on every unit once the conversation has a handle; this drives that sequence
// through the same steps runCopilot takes after the client is up (prompt →
// attempt → continuity → reportDone) against a fake SDK client, never a real
// model. runCopilot itself loads the real SDK in getClient() and is not called.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

process.env.CONTROL_URL = 'http://127.0.0.1:1';
process.env.CONVO_ID = 'conv-seq';
process.env.COPILOT_GITHUB_TOKEN = 'test-token';
process.env.REPO_URL = '';
process.env.HOME = fs.mkdtempSync(path.join(os.tmpdir(), 'agentops-copilot-seq-home-'));
process.env.WORKSPACE = fs.mkdtempSync(path.join(os.tmpdir(), 'agentops-copilot-seq-ws-'));

const { resolvePrompt, contextIdOf, attempt, finish, resolveContinuity, reportDone } = require('./runtime');

// recordingClient records every SDK open and every prompt sent, and answers
// each with a canned reply, so a test asserts WHICH call opened the session.
function recordingClient() {
  const calls = [];
  const session = (reply) => ({
    on: () => () => {},
    sendAndWait: async ({ prompt }) => { calls.push({ op: 'send', prompt }); return { data: { content: reply } }; },
    disconnect: async () => {},
  });
  return {
    calls,
    createSession: async (cfg) => { calls.push({ op: 'create', sessionId: cfg.sessionId }); return session('created'); },
    resumeSession: async (id) => { calls.push({ op: 'resume', id }); return session('resumed'); },
  };
}

// runUnit mirrors runCopilot's tail and the loop's report, returning the body
// the manager would receive on /work/done.
async function runUnit(t, client, unit) {
  const p = resolvePrompt(unit);
  assert.ifError(p.error);
  const first = await attempt(client, unit, {}, p.prompt, []);
  const id = contextIdOf(unit);
  const out = !id
    ? finish(first, 'new')
    : await resolveContinuity(id, first, () => attempt(client, unit, {}, p.prompt, []));
  let body;
  const real = global.fetch;
  global.fetch = async (_url, init) => { body = JSON.parse(init.body); return { ok: true, status: 200 }; };
  try { await reportDone(unit, out); } finally { global.fetch = real; }
  return body;
}

const opens = (client) => client.calls.filter((c) => c.op !== 'send');

test('the sequence: fresh, then a task unit, then a reply, each seeing the same context', async (t) => {
  const client = recordingClient();

  // A: fresh, no handle.
  const a = await runUnit(t, client, { runId: 'a', promptText: 'first question' });
  const H = a.runtimeContextId;
  assert.ok(H, 'unit A reports a handle');
  assert.deepStrictEqual(opens(client), [{ op: 'create', sessionId: H }]);
  assert.strictEqual(a.continuity, 'new');
  assert.strictEqual(a.sessionId, H);

  // B: framed as a TASK, carrying the handle under both names.
  const taskText = 'The user sent this task:\n\n> member result';
  const b = await runUnit(t, client, { runId: 'b', promptText: taskText, runtimeContextId: H, resumeSessionId: H });
  assert.deepStrictEqual(opens(client).slice(1), [{ op: 'resume', id: H }], 'resumes H, creates nothing');
  assert.strictEqual(b.runtimeContextId, H);
  assert.strictEqual(b.continuity, 'continued');
  assert.ok(client.calls.some((c) => c.op === 'send' && c.prompt === taskText), 'the task text reached the session');

  // C: a reply carrying H.
  const c = await runUnit(t, client, { runId: 'c', promptText: 'a plain reply', runtimeContextId: H });
  assert.deepStrictEqual(opens(client).slice(2), [{ op: 'resume', id: H }]);
  assert.strictEqual(c.runtimeContextId, H);
  assert.strictEqual(c.continuity, 'continued');
  assert.strictEqual(opens(client).filter((o) => o.op === 'create').length, 1, 'only one session was ever created');
});

test('the retired field alone still resumes the handle', async (t) => {
  const client = recordingClient();
  const body = await runUnit(t, client, { runId: 'r', promptText: 'x', resumeSessionId: 'legacy-H' });
  assert.deepStrictEqual(opens(client), [{ op: 'resume', id: 'legacy-H' }]);
  assert.strictEqual(body.runtimeContextId, 'legacy-H');
  assert.strictEqual(body.continuity, 'continued');
});

test('control: a unit with no handle creates a new session with a different id', async (t) => {
  const client = recordingClient();
  const a = await runUnit(t, client, { runId: 'a', promptText: 'one' });
  const b = await runUnit(t, client, { runId: 'b', promptText: 'The user sent this task:\n\n> two' });
  assert.deepStrictEqual(opens(client).map((o) => o.op), ['create', 'create']);
  assert.notStrictEqual(b.runtimeContextId, a.runtimeContextId);
  assert.strictEqual(b.continuity, 'new');
});
