// cd runtime-claude && node --test
//
// openspec/changes/member-shared-workspace/tasks.md 5.2 — RT-5: a work unit
// carrying `repoContext: omit` MUST suppress every path the SDK has for
// loading the checkout's own CLAUDE.md/.claude/ content, by setting
// `settingSources: []`. Absent/`'load'` must leave today's behaviour
// unchanged (design.md's Context section: no `settingSources` override, so
// the SDK's own default applies, same as before this change).
//
// `repoContext` must also join the session fingerprint (D4/D6 in
// design.md): `settingSources` is a query()-wide option set once at
// openSession, so a conversation that runs one unit `omit` and the next
// absent/`load` (or the reverse) must force a re-open, or the stale
// `settingSources` from the session-opening unit would silently keep
// applying to a unit that asked for the opposite.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

process.env.CONTROL_URL = 'http://127.0.0.1:1';
process.env.CONVO_ID = 'conv-repocontext';
const WORKSPACE = tmp('agentops-repocontext-ws-');
process.env.WORKSPACE = WORKSPACE;

const {
  computeFingerprint, changedFingerprintFields, fingerprintsEqual,
  openSession, executeUnit,
  __setQueryForTest, __resetLiveSessionForTest,
} = require('./runtime');

function resultEvent(sessionId, text) {
  return { type: 'result', subtype: 'success', num_turns: 1, duration_ms: 1, result: text, is_error: false, session_id: sessionId };
}

function fakeQueryRecordingOptions() {
  const calls = [];
  function fakeQuery({ options } = {}) {
    calls.push(options);
    const events = [resultEvent('sess-1', 'ok')];
    return {
      async next() { return events.length ? { value: events.shift(), done: false } : { value: undefined, done: true }; },
      async close() {},
      async interrupt() {},
    };
  }
  fakeQuery.calls = calls;
  return fakeQuery;
}

function freshSession(t) {
  __resetLiveSessionForTest();
  t.after(() => { __resetLiveSessionForTest(); __setQueryForTest(null); });
}

// ---- openSession: the SDK option itself -----------------------------------

test('openSession sets settingSources to [] when the unit carries repoContext: omit', (t) => {
  freshSession(t);
  const fakeQuery = fakeQueryRecordingOptions();
  __setQueryForTest(fakeQuery);

  const unit = { runId: 'r1', repoContext: 'omit' };
  openSession(unit, computeFingerprint(unit, {}, []), [], {});

  assert.strictEqual(fakeQuery.calls.length, 1);
  assert.deepStrictEqual(fakeQuery.calls[0].settingSources, []);
});

test('openSession leaves settingSources unset when repoContext is absent', (t) => {
  freshSession(t);
  const fakeQuery = fakeQueryRecordingOptions();
  __setQueryForTest(fakeQuery);

  const unit = { runId: 'r1' };
  openSession(unit, computeFingerprint(unit, {}, []), [], {});

  assert.strictEqual(fakeQuery.calls.length, 1);
  assert.strictEqual(Object.hasOwn(fakeQuery.calls[0], 'settingSources'), false, 'absent repoContext must not add a settingSources override at all — pinning today\'s default behaviour, not merely "not []"');
});

test('openSession leaves settingSources unset when repoContext is explicitly load', (t) => {
  freshSession(t);
  const fakeQuery = fakeQueryRecordingOptions();
  __setQueryForTest(fakeQuery);

  const unit = { runId: 'r1', repoContext: 'load' };
  openSession(unit, computeFingerprint(unit, {}, []), [], {});

  assert.strictEqual(fakeQuery.calls.length, 1);
  assert.strictEqual(Object.hasOwn(fakeQuery.calls[0], 'settingSources'), false, 'explicit load must behave identically to absent — no override');
});

// ---- the fingerprint: repoContext must force a re-open on change ----------

test('computeFingerprint normalizes repoContext: absent and "load" fingerprint identically, "omit" differently', () => {
  const absent = computeFingerprint({}, {}, []);
  const explicitLoad = computeFingerprint({ repoContext: 'load' }, {}, []);
  const omit = computeFingerprint({ repoContext: 'omit' }, {}, []);

  assert.strictEqual(absent.repoContext, explicitLoad.repoContext, 'absent and "load" must be the same fingerprint value');
  assert.notStrictEqual(absent.repoContext, omit.repoContext);
  assert.strictEqual(fingerprintsEqual(absent, omit), false);
  assert.deepStrictEqual(changedFingerprintFields(absent, omit), ['repoContext']);
});

test('two units differing only in repoContext (omit vs absent) force a session re-open through executeUnit', async (t) => {
  freshSession(t);
  const fakeQuery = (() => {
    const sessions = [];
    function fq({ options }) {
      const events = [resultEvent(`sess-${sessions.length + 1}`, 'ok')];
      const session = { options, events };
      sessions.push(session);
      return {
        async next() { return session.events.length ? { value: session.events.shift(), done: false } : { value: undefined, done: true }; },
        async close() {},
        async interrupt() {},
      };
    }
    fq.sessions = sessions;
    return fq;
  })();
  __setQueryForTest(fakeQuery);

  const out1 = await executeUnit({ runId: 'r1', promptText: 'hi', repoContext: 'omit' });
  assert.strictEqual(out1.status, 'succeeded');
  assert.strictEqual(fakeQuery.sessions.length, 1);
  assert.deepStrictEqual(fakeQuery.sessions[0].options.settingSources, []);

  const out2 = await executeUnit({ runId: 'r2', promptText: 'hi' }); // repoContext absent now
  assert.strictEqual(out2.status, 'succeeded');
  assert.strictEqual(fakeQuery.sessions.length, 2, 'repoContext flipping from omit to absent must re-open the session, never reuse the stale settingSources');
  assert.strictEqual(Object.hasOwn(fakeQuery.sessions[1].options, 'settingSources'), false, 'the re-opened session must not inherit the first unit\'s settingSources: []');
});

// A reused session serves both units off the ONE already-open query(), so
// unlike fakeQueryRecordingOptions (one event, one query() call, matching
// executeUnit tests that each open their own fresh session) this fake must
// queue an event for each push into that one still-open generator.
function fakeQueryServingTwoTurns() {
  const calls = [];
  function fakeQuery({ options } = {}) {
    calls.push(options);
    const events = [resultEvent('sess-1', 'first'), resultEvent('sess-1', 'second')];
    return {
      async next() { return events.length ? { value: events.shift(), done: false } : { value: undefined, done: true }; },
      async close() {},
      async interrupt() {},
    };
  }
  fakeQuery.calls = calls;
  return fakeQuery;
}

test('two units both carrying no repoContext reuse the open session, never re-opening over it', async (t) => {
  freshSession(t);
  const fakeQuery = fakeQueryServingTwoTurns();
  __setQueryForTest(fakeQuery);

  const out1 = await executeUnit({ runId: 'r1', promptText: 'hi' });
  assert.strictEqual(out1.status, 'succeeded');
  assert.strictEqual(fakeQuery.calls.length, 1);

  const out2 = await executeUnit({ runId: 'r2', promptText: 'hi' });
  assert.strictEqual(out2.status, 'succeeded');
  assert.strictEqual(fakeQuery.calls.length, 1, 'identical repoContext (both absent) must not force a second session open');
});

// ---- the member's own identity still loads under omit ---------------------

test('a named agent still contributes its declared tools with repoContext: omit set', async (t) => {
  freshSession(t);
  const agentsDir = path.join(WORKSPACE, '.claude', 'agents');
  fs.mkdirSync(agentsDir, { recursive: true });
  fs.writeFileSync(path.join(agentsDir, 'tester.md'), '---\ntools: Read,Grep\n---\n');

  const fakeQuery = fakeQueryRecordingOptions();
  __setQueryForTest(fakeQuery);

  const out = await executeUnit({ runId: 'r1', promptText: 'hi', agent: 'tester', repoContext: 'omit' });
  assert.strictEqual(out.status, 'succeeded');
  assert.deepStrictEqual(
    fakeQuery.calls[0].tools.slice().sort(),
    ['Grep', 'Read'],
    'the named agent\'s own declared tools must still compose the offered built-ins under omit — omit drops the CHECKOUT\'s other context, not the member\'s own identity',
  );
  assert.deepStrictEqual(fakeQuery.calls[0].settingSources, [], 'omit must still suppress the checkout\'s other settingSources alongside the named agent loading normally');
});

test('a unit naming agentFile still reads that definition\'s declared tools with repoContext: omit set', async (t) => {
  freshSession(t);
  const agentFileDir = fs.mkdtempSync(path.join(WORKSPACE, 'other-repo-'));
  const agentFile = path.join(agentFileDir, 'other-repo-agent.md');
  fs.writeFileSync(agentFile, '---\ntools: Bash\n---\n');

  const fakeQuery = fakeQueryRecordingOptions();
  __setQueryForTest(fakeQuery);

  const out = await executeUnit({ runId: 'r1', promptText: 'hi', agentFile, repoContext: 'omit' });
  assert.strictEqual(out.status, 'succeeded');
  assert.deepStrictEqual(fakeQuery.calls[0].tools, ['Bash'], 'agentFile\'s own declared tools must still load under omit');
  assert.deepStrictEqual(fakeQuery.calls[0].settingSources, []);
});
