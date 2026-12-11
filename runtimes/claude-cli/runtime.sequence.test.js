// cd runtimes/claude-cli && node --test
//
// A conversation's runtime must see its OWN earlier context on EVERY unit.
// The manager sends runtimeContextId (and the retired resumeSessionId) on each
// unit once the conversation has a handle — including a unit framed as a TASK,
// which is how a Coordinator member's result arrives. This drives that whole
// sequence (fresh, task, reply) through runClaude() and reportDone() against a
// real subprocess standing in for the `claude` CLI, recording its argv. No
// model is ever called.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const tmp = (prefix) => fs.mkdtempSync(path.join(os.tmpdir(), prefix));

// The fake CLI appends its argv (one JSON array per line) to $FAKE_ARGV_LOG and
// answers with the session id it was asked to resume, or a freshly minted one.
const FAKE_CLAUDE = `#!/bin/sh
node -e 'require("fs").appendFileSync(process.env.FAKE_ARGV_LOG, JSON.stringify(process.argv.slice(1)) + "\\n")' -- "$@"
sid="sess-minted-H"
for a in "$@"; do
  case "$a" in --resume=*) sid="\${a#--resume=}" ;; esac
done
echo '{"type":"result","subtype":"success","num_turns":1,"duration_ms":1,"result":"ok","session_id":"'"$sid"'"}'
exit 0
`;

const binDir = tmp('agentops-seq-bin-');
fs.writeFileSync(path.join(binDir, 'claude'), FAKE_CLAUDE, { mode: 0o755 });
const argvLog = path.join(tmp('agentops-seq-log-'), 'argv.jsonl');
fs.writeFileSync(argvLog, '');

process.env.PATH = `${binDir}${path.delimiter}${process.env.PATH}`;
process.env.FAKE_ARGV_LOG = argvLog;
process.env.CONTROL_URL = 'http://127.0.0.1:1';
process.env.CONVO_ID = 'conv-seq';
process.env.WORKSPACE = tmp('agentops-seq-ws-');
process.env.HOME = tmp('agentops-seq-home-');

const { runClaude, reportDone } = require('./runtime');

// invocations returns every argv the fake CLI has been spawned with so far.
const invocations = () =>
  fs.readFileSync(argvLog, 'utf8').split('\n').filter(Boolean).map((l) => JSON.parse(l));

// lastArgv runs one unit and returns the outcome plus the argv of ITS spawn.
async function drive(unit) {
  const before = invocations().length;
  const out = await runClaude(unit);
  const all = invocations();
  assert.strictEqual(all.length, before + 1, 'exactly one CLI spawn per unit');
  return { out, argv: all[all.length - 1] };
}

const resumeOf = (argv) => {
  // buildClaudeArgs emits one joined token: --resume=<id> (tools.js).
  const flag = argv.find((a) => a.startsWith('--resume'));
  return flag === undefined ? null : flag.slice('--resume='.length);
};

// report runs reportDone against a stubbed fetch and returns the body it sent.
async function report(unit, out) {
  const realFetch = global.fetch;
  let body;
  global.fetch = async (_url, init) => { body = JSON.parse(init.body); return { ok: true, status: 200 }; };
  try { await reportDone(unit, out); } finally { global.fetch = realFetch; }
  return body;
}

test('a conversation keeps its own context across a fresh unit, a task-framed unit and a reply', async () => {
  // (1) unit A: fresh, no handle.
  const a = await drive({ promptText: 'first input', runId: 'r-a' });
  assert.strictEqual(resumeOf(a.argv), null, 'a fresh unit is spawned without --resume');
  assert.ok(!a.argv.some((x) => x.startsWith('--resume')));
  assert.strictEqual(a.out.continuity, 'new');
  const H = a.out.sessionId;
  assert.strictEqual(H, 'sess-minted-H');
  const reportedA = await report({ runId: 'r-a' }, a.out);
  assert.strictEqual(reportedA.runtimeContextId, H, 'the handle is reported as runtimeContextId');

  // (2) unit B: a Coordinator member's result arrives framed as a TASK.
  const b = await drive({
    promptText: 'The user sent this task:\n\n> member result',
    runId: 'r-b', runtimeContextId: H, resumeSessionId: H,
  });
  assert.strictEqual(resumeOf(b.argv), H, 'a task-framed unit still resumes the conversation');
  assert.strictEqual(b.out.sessionId, H);
  assert.strictEqual(b.out.continuity, 'continued');
  assert.strictEqual((await report({ runId: 'r-b' }, b.out)).runtimeContextId, H);

  // (3) unit C: an ordinary reply.
  const c = await drive({ promptText: 'a reply', runId: 'r-c', runtimeContextId: H, resumeSessionId: H });
  assert.strictEqual(resumeOf(c.argv), H);
  assert.strictEqual(c.out.sessionId, H);
  assert.strictEqual(c.out.continuity, 'continued');
  assert.strictEqual((await report({ runId: 'r-c' }, c.out)).runtimeContextId, H);
});

test('the retired resumeSessionId alone still resumes that session', async () => {
  const { out, argv } = await drive({ promptText: 'hi', runId: 'r-retired', resumeSessionId: 'sess-retired' });
  assert.strictEqual(resumeOf(argv), 'sess-retired');
  assert.strictEqual(out.continuity, 'continued');
});

test('negative control: a unit with no handle is spawned without --resume, whatever its framing', async () => {
  const { out, argv } = await drive({ promptText: 'The user sent this task:\n\n> member result', runId: 'r-none' });
  assert.strictEqual(resumeOf(argv), null);
  assert.strictEqual(out.continuity, 'new');
  assert.notStrictEqual(out.sessionId, 'sess-retired', 'a fresh unit must not inherit another conversation\'s handle');
});
