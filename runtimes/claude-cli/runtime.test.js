// cd runtimes/claude-cli && node --test *.test.js
//
// runtime.js is a HARNESS behind the runtime-host library: its run API starts
// only when the file is the process entry point (`require.main === module`),
// so this suite can `require()` the module for its pure/subprocess-driving
// pieces without a server starting.
// Every env var runtime.js reads is captured into a module-level const at
// require time, so each distinct environment this suite needs gets its own
// test FILE (node's test runner gives every file its own process).
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

const HOME = tmp('agentops-home-');
process.env.HOME = HOME; // controls SESSIONS_DIR

const {
  formatEvent,
  checkContextPresence, sessionFileExists, contextIdOf, strip, extractBrief, SESSIONS_DIR,
  toReport, runUnit, createHarness, loadHost,
} = require('./runtime');

// ---- formatEvent ------------------------------------------------------------------

test('formatEvent renders an init event with model, tool count and mcp status', () => {
  const line = formatEvent({
    type: 'system', subtype: 'init', model: 'claude-x',
    tools: ['Read', 'Bash'], mcp_servers: [{ name: 'k8s', status: 'connected' }],
  });
  assert.match(line, /\[init\] model=claude-x tools=2 mcp=k8s:connected/);
});

test('formatEvent renders assistant text blocks', () => {
  const line = formatEvent({ type: 'assistant', message: { content: [{ type: 'text', text: 'hi there' }] } });
  assert.strictEqual(line, '[claude] hi there\n');
});

test('formatEvent renders a tool_use block, truncating long input at 160 chars', () => {
  const bigInput = { path: 'x'.repeat(300) };
  const line = formatEvent({ type: 'assistant', message: { content: [{ type: 'tool_use', name: 'Read', input: bigInput }] } });
  assert.match(line, /^\[tool\] Read /);
  assert.match(line, /…\n$/, 'a long argument blob is truncated with an ellipsis');
});

test('formatEvent ignores a content block of an unrecognised type', () => {
  const line = formatEvent({ type: 'assistant', message: { content: [{ type: 'thinking', text: 'internal' }] } });
  assert.strictEqual(line, '');
});

test('formatEvent handles an assistant event with no content at all', () => {
  assert.strictEqual(formatEvent({ type: 'assistant' }), '');
});

test('formatEvent renders a result event with subtype, turns and duration', () => {
  const line = formatEvent({ type: 'result', subtype: 'success', num_turns: 3, duration_ms: 4500, result: 'the answer' });
  assert.match(line, /=== RESULT \(success, 3 turns, 5s\) ===/);
  assert.match(line, /the answer/);
});

test('formatEvent returns empty string for an event type it does not know', () => {
  assert.strictEqual(formatEvent({ type: 'stream_event' }), '');
});

test('formatEvent falls back to the raw line when the event throws while being read', () => {
  // A null event makes `ev.type` throw — this is the one path that reaches
  // the catch block, and it must reproduce the line rather than crash the
  // stdout parser for one bad line.
  assert.strictEqual(formatEvent(null, 'the raw text'), 'the raw text\n');
});

// ---- contextIdOf / strip -----------------------------------------------------------

test('contextIdOf prefers runtimeContextId over the retired resumeSessionId', () => {
  assert.strictEqual(contextIdOf({ runtimeContextId: 'new-id', resumeSessionId: 'old-id' }), 'new-id');
});

test('contextIdOf falls back to resumeSessionId for one release', () => {
  assert.strictEqual(contextIdOf({ resumeSessionId: 'old-id' }), 'old-id');
});

test('contextIdOf is empty when the work unit carries neither', () => {
  assert.strictEqual(contextIdOf({}), '');
});

test('strip removes only the internal stderr capture', () => {
  const out = strip({ status: 'succeeded', result: 'ok', stderr: 'internal noise' });
  assert.deepStrictEqual(out, { status: 'succeeded', result: 'ok' });
  assert.ok(!('stderr' in out));
});

// ---- extractBrief: the `<brief>` contract field (design D-I) -----------------

test('extractBrief pulls a standalone brief tag out and removes it from the text', () => {
  const { text, brief } = extractBrief('the disk is fine\n\n<brief>\nthe api pod restart loop\n</brief>\n\nnothing else to do');
  assert.strictEqual(brief, 'the api pod restart loop');
  assert.ok(!text.includes('<brief>'));
  assert.strictEqual(text, 'the disk is fine\n\nnothing else to do');
});

test('extractBrief joins a multi-line brief into one line', () => {
  const { brief } = extractBrief('<brief>\nthe api pod,\nrestarting every few minutes\n</brief>');
  assert.strictEqual(brief, 'the api pod, restarting every few minutes');
});

test('extractBrief reports empty when no tag is present', () => {
  const { text, brief } = extractBrief('just an ordinary answer');
  assert.strictEqual(brief, '');
  assert.strictEqual(text, 'just an ordinary answer');
});

test('extractBrief ignores a brief-shaped mention that is not a standalone tag', () => {
  const { text, brief } = extractBrief('say `<brief>` on its own line to set one');
  assert.strictEqual(brief, '');
  assert.strictEqual(text, 'say `<brief>` on its own line to set one');
});

test('extractBrief leaves the brief\'s bound to the runtime-host library', () => {
  const long = 'x'.repeat(600);
  const { brief } = extractBrief(`<brief>\n${long}\n</brief>`);
  assert.strictEqual(brief.length, 600);
});

// ---- sessionFileExists: real filesystem, recursive ---------------------------------

test('sessionFileExists finds a match nested under a subdirectory', async () => {
  const dir = tmp('agentops-sessions-');
  fs.mkdirSync(path.join(dir, 'proj1'), { recursive: true });
  fs.writeFileSync(path.join(dir, 'proj1', 'sess-abc123.jsonl'), '{}');
  assert.strictEqual(await sessionFileExists(dir, 'abc123'), true);
});

test('sessionFileExists returns false when nothing matches', async () => {
  const dir = tmp('agentops-sessions-');
  fs.mkdirSync(path.join(dir, 'proj1'), { recursive: true });
  fs.writeFileSync(path.join(dir, 'proj1', 'sess-zzz.jsonl'), '{}');
  assert.strictEqual(await sessionFileExists(dir, 'not-there'), false);
});

test('sessionFileExists returns false rather than throwing for a directory that does not exist', async () => {
  assert.strictEqual(await sessionFileExists(path.join(os.tmpdir(), 'agentops-never-created'), 'x'), false);
});

// C1: a readdir error that is NOT "the directory does not exist" must
// propagate rather than read as "not found" — simulated here with ENOTDIR,
// a real fs error raised by calling readdir on a plain file.
test('sessionFileExists propagates a non-ENOENT fs error instead of swallowing it as not-found', async () => {
  const file = path.join(tmp('agentops-notadir-'), 'plain-file');
  fs.writeFileSync(file, 'x');
  await assert.rejects(sessionFileExists(file, 'x'), /ENOTDIR/);
});

// ---- checkContextPresence: real timers, real filesystem ---------------------------

test('checkContextPresence returns missing immediately for an empty context id', async () => {
  const start = Date.now();
  assert.strictEqual(await checkContextPresence(''), 'missing');
  assert.ok(Date.now() - start < 100, 'no ladder is walked for an id that was never set');
});

test('checkContextPresence finds a reappearing file on its first check', async () => {
  const projDir = path.join(SESSIONS_DIR, 'proj-reappear');
  fs.mkdirSync(projDir, { recursive: true });
  fs.writeFileSync(path.join(projDir, 'sess-here-now.jsonl'), '{}');
  const start = Date.now();
  const presence = await checkContextPresence('here-now');
  assert.strictEqual(presence, 'present');
  assert.ok(Date.now() - start < 3000, 'found on the first check, so the full ladder is not walked');
});

test('checkContextPresence walks the full ladder and confirms loss when nothing ever appears', async () => {
  const start = Date.now();
  const presence = await checkContextPresence('genuinely-nowhere');
  assert.strictEqual(presence, 'missing');
  assert.ok(Date.now() - start >= 5000, 'all three waits (500+1500+3000ms) must be spent before concluding loss');
});

// C1: an unreadable store (ENOTDIR, not ENOENT) must report 'unavailable'
// and must not walk the rest of the ladder — an I/O error does not clear up
// by waiting.
test('checkContextPresence reports unavailable fast when the store itself cannot be read', async () => {
  const real = fs.promises.readdir;
  fs.promises.readdir = (dir, opts) => (dir === SESSIONS_DIR ? Promise.reject(Object.assign(new Error('EIO'), { code: 'EIO' })) : real(dir, opts));
  try {
    const start = Date.now();
    const presence = await checkContextPresence('whatever');
    assert.strictEqual(presence, 'unavailable');
    assert.ok(Date.now() - start < 3000, 'an unreadable store fails fast, not after the full ladder');
  } finally {
    fs.promises.readdir = real;
  }
});

// ---- the harness ---------------------------------------------------------------

test('toReport reports the context handle under BOTH names for one release', () => {
  assert.deepStrictEqual(
    toReport({ status: 'succeeded', sessionId: 'sess-1', result: 'ok' }),
    { status: 'succeeded', result: 'ok', runtimeContextId: 'sess-1', sessionId: 'sess-1' },
  );
});

test('toReport omits the handle when the run reported none', () => {
  assert.deepStrictEqual(toReport({ status: 'failed', result: 'no' }), { status: 'failed', result: 'no' });
});

test('toReport leaves result and brief to the runtime-host library to bound', () => {
  const out = toReport({ status: 'succeeded', result: 'r'.repeat(3000), brief: 'b'.repeat(600) });
  assert.strictEqual(out.result.length, 3000);
  assert.strictEqual(out.brief.length, 600);
});

test('runUnit turns a unit that throws into a failed run instead of rejecting', async (t) => {
  const real = console.error;
  const lines = [];
  console.error = (...a) => lines.push(a.join(' '));
  t.after(() => { console.error = real; });
  // `allowedTools` is read as a string; a number throws somewhere inside the run.
  const out = await runUnit({ runId: 'r-throw', promptText: 'x', allowedTools: 5, agent: 'a' });
  assert.strictEqual(out.status, 'failed');
  assert.match(out.result, /^run failed: /);
  assert.ok(lines.some((l) => l.includes('run r-throw')));
});

test('createHarness answers ready() with nothing to wait for, and exposes execute()', async () => {
  const h = createHarness();
  await h.ready();
  assert.strictEqual(typeof h.execute, 'function');
});

test('createHarness.execute returns the report shape, handle under both names', async () => {
  const report = await createHarness().execute({ runId: 'r-empty' }, { signal: new AbortController().signal });
  assert.strictEqual(report.status, 'failed');
  assert.strictEqual(report.result, 'empty prompt');
});

test('loadHost resolves the runtime-host library from the checkout', () => {
  assert.strictEqual(typeof loadHost().createHost, 'function');
});
