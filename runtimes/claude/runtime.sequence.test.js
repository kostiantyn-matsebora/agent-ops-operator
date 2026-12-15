// cd runtimes/claude && node --test
//
// A conversation's runtime must see its OWN earlier context on EVERY unit.
// The manager sends runtimeContextId (and the retired resumeSessionId) on
// every unit once the conversation has a handle — including a unit framed as
// a TASK (a Coordinator member's result arrives as one). This drives the
// runtime through that whole sequence with a scripted fake query(), never the
// real SDK.
//
// The handle a report carries is `out.sessionId` of executeUnit(): reportDone
// copies it to runtimeContextId (and sessionId) unchanged.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const tmp = (prefix) => fs.mkdtempSync(path.join(os.tmpdir(), prefix));
process.env.HOME = tmp('agentops-sequence-home-');
process.env.MCP_CONFIG = path.join(tmp('agentops-sequence-mcp-'), 'absent-mcp.json');

const {
  executeUnit, SESSIONS_DIR,
  __setQueryForTest, __getLiveSessionForTest, __resetLiveSessionForTest,
} = require('./runtime');

const HANDLE = 'sess-H';
const TASK_PROMPT = 'The user sent this task:\n\n> member result';

function makeFakeQuery(sessionsScript) {
  const sessions = [];
  function fakeQuery({ options } = {}) {
    const session = { events: (sessionsScript[sessions.length] || []).slice(), closed: false, options };
    sessions.push(session);
    return {
      async next() {
        if (!session.events.length) return { value: undefined, done: true };
        return { value: session.events.shift(), done: false };
      },
      async close() { session.closed = true; },
      async interrupt() {},
    };
  }
  fakeQuery.sessions = sessions;
  return fakeQuery;
}

function resultEvent(sessionId, text) {
  return { type: 'result', subtype: 'success', num_turns: 1, duration_ms: 5, result: text, is_error: false, session_id: sessionId };
}

// The pod's own context store: the ladder only runs on a failed resume, but a
// present session file keeps a scripted failure from being read as a loss.
function writeSessionFile(contextId) {
  const dir = path.join(SESSIONS_DIR, `proj-${contextId}`);
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, `sess-${contextId}.jsonl`), '{}');
}

function freshProcess(t) {
  __resetLiveSessionForTest();
  t.after(() => __resetLiveSessionForTest());
}

test('a conversation keeps its handle across a fresh unit, a task-framed unit and a reply', async (t) => {
  freshProcess(t);
  const fake = makeFakeQuery([[resultEvent(HANDLE, 'A done'), resultEvent(HANDLE, 'B done'), resultEvent(HANDLE, 'C done')]]);
  __setQueryForTest(fake);

  // (1) unit A: fresh, no handle.
  const a = await executeUnit({ runId: 'a', promptText: 'start' });
  assert.strictEqual(a.status, 'succeeded');
  assert.strictEqual(a.sessionId, HANDLE, 'the report carries the handle the vendor reported');
  assert.strictEqual(a.continuity, 'new');
  assert.strictEqual(fake.sessions.length, 1);
  assert.strictEqual(fake.sessions[0].options.resume, undefined, 'a fresh unit opens with no resume');

  // (2) unit B: framed as a task, carrying the handle under both names.
  const b = await executeUnit({ runId: 'b', promptText: TASK_PROMPT, runtimeContextId: HANDLE, resumeSessionId: HANDLE });
  assert.strictEqual(b.status, 'succeeded');
  assert.strictEqual(b.sessionId, HANDLE);
  assert.strictEqual(b.continuity, 'continued');
  assert.strictEqual(fake.sessions.length, 1, 'the live session is reused, never re-opened as a different one');
  assert.strictEqual(fake.sessions[0].closed, false);

  // (3) unit C: a reply carrying the handle.
  const c = await executeUnit({ runId: 'c', promptText: 'a reply', runtimeContextId: HANDLE, resumeSessionId: HANDLE });
  assert.strictEqual(c.status, 'succeeded');
  assert.strictEqual(c.sessionId, HANDLE);
  assert.strictEqual(c.continuity, 'continued');
  assert.strictEqual(fake.sessions.length, 1, 'still the one session across all three units');
  assert.ok(fake.sessions.every((s) => s.options.resume !== 'something-else'));
});

test('a task-framed unit carrying the handle on a pod whose live session is gone opens with resume === handle', async (t) => {
  freshProcess(t);
  writeSessionFile(HANDLE);
  const fake = makeFakeQuery([[resultEvent(HANDLE, 'B done')]]);
  __setQueryForTest(fake);
  assert.strictEqual(__getLiveSessionForTest(), null, 'a fresh process holds no live session');

  const b = await executeUnit({ runId: 'b', promptText: TASK_PROMPT, runtimeContextId: HANDLE, resumeSessionId: HANDLE });
  assert.strictEqual(fake.sessions.length, 1);
  assert.strictEqual(fake.sessions[0].options.resume, HANDLE, 'the SDK is asked to resume the conversation, not start a new one');
  assert.strictEqual(b.status, 'succeeded');
  assert.strictEqual(b.sessionId, HANDLE);
  assert.strictEqual(b.continuity, 'continued');
});

test('a reply carrying only the retired resumeSessionId name still opens with resume === handle', async (t) => {
  freshProcess(t);
  const fake = makeFakeQuery([[resultEvent(HANDLE, 'done')]]);
  __setQueryForTest(fake);

  const out = await executeUnit({ runId: 'r', promptText: 'a reply', resumeSessionId: HANDLE });
  assert.strictEqual(fake.sessions[0].options.resume, HANDLE);
  assert.strictEqual(out.continuity, 'continued');
});

// Negative control: the same assertion shape must be able to fail.
test('NEGATIVE: a unit without the handle on a fresh process opens with no resume and reports a new context', async (t) => {
  freshProcess(t);
  const fake = makeFakeQuery([[resultEvent('sess-other', 'fresh')]]);
  __setQueryForTest(fake);

  const out = await executeUnit({ runId: 'n', promptText: TASK_PROMPT });
  assert.strictEqual(fake.sessions.length, 1);
  assert.strictEqual(fake.sessions[0].options.resume, undefined);
  assert.notStrictEqual(fake.sessions[0].options.resume, HANDLE, 'resume === handle would be false here, so that assertion can fail');
  assert.strictEqual(out.continuity, 'new');
  assert.notStrictEqual(out.sessionId, HANDLE);
});
