// cd runtimes/claude-cli && node --test *.test.js
//
// openspec/changes/runtime-trace, tasks.md 3.4 — traceEventsFor (the pure
// read of one stream-json line) and its wiring through runClaude()/
// spawnClaude() against a REAL subprocess standing in for `claude` (same
// fake-binary-on-PATH pattern as runtime.cli.test.js, own binDir so this
// file's PATH/env mutations never interact with that one — node --test
// runs each file in its own process). RT-8 (report/reply unchanged) is
// proven here directly, not just by the untouched suites continuing to pass.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

// One stream-json run carrying a thinking block, a tool_use/tool_result
// pair and a final text block — the same shape runtimes/claude's SDK-backed
// test feeds through __setQueryForTest, here as real lines a real process
// prints, matching how claude-cli actually gets its events.
const FAKE_CLAUDE = `#!/bin/sh
case "$FAKE_MODE" in
  trace)
    echo '{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"checking the PR list","signature":"sig"}]}}'
    echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call-1","name":"Bash","input":{"command":"gh pr list"}}]}}'
    echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call-1","content":"#482 open","is_error":false}]}}'
    echo '{"type":"assistant","message":{"content":[{"type":"text","text":"Found one open PR."}]}}'
    echo '{"type":"result","subtype":"success","num_turns":1,"duration_ms":5,"result":"Found one open PR.","session_id":"sess-1"}'
    exit 0
    ;;
esac
`;

const binDir = tmp('agentops-trace-fakebin-');
const claudePath = path.join(binDir, 'claude');
fs.writeFileSync(claudePath, FAKE_CLAUDE, { mode: 0o755 });

process.env.PATH = `${binDir}${path.delimiter}${process.env.PATH}`;
process.env.CONTROL_URL = 'http://127.0.0.1:1';
process.env.CONVO_ID = 'conv-trace-cli';
process.env.WORKSPACE = tmp('agentops-trace-ws-');
process.env.HOME = tmp('agentops-trace-home-');
process.env.FAKE_MODE = 'trace';

const { runClaude, traceEventsFor, stringifyToolResult, __setTraceForTest } = require('./runtime');

function fakeTraceSender() {
  const emitted = [];
  const calls = { beginRun: [], endRun: 0 };
  return {
    emitted, calls,
    beginRun(id) { calls.beginRun.push(id); },
    emit(ev) { emitted.push(ev); },
    endRun() { calls.endRun++; },
  };
}

// ---- traceEventsFor, a pure read of one stream-json line --------------------

test('traceEventsFor emits text for a complete text content block', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'text', text: 'hello' }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'text', text: 'hello' }]);
});

test('traceEventsFor emits thinking for a thinking content block, reading the CLI\'s own `thinking` field', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'thinking', thinking: 'let me check', signature: 'sig' }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'thinking', text: 'let me check' }]);
});

test('traceEventsFor emits tool.start for a tool_use block, with the input stringified as arguments', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'call-1', name: 'Bash', input: { command: 'ls' } }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'tool.start', toolCallId: 'call-1', tool: 'Bash', arguments: '{"command":"ls"}' }]);
});

test('traceEventsFor emits tool.end for a tool_result block on a user-role message', () => {
  const ev = { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'call-1', content: 'ok', is_error: false }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'tool.end', toolCallId: 'call-1', success: true, output: 'ok' }]);
});

test('traceEventsFor never produces a tool.update — this runtime requests no partial/streaming messages (D11)', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'tool_use_delta', id: 'call-1' }] } };
  assert.deepStrictEqual(traceEventsFor(ev), []);
});

test('traceEventsFor ignores system/result events — no kind is synthesized for them', () => {
  assert.deepStrictEqual(traceEventsFor({ type: 'system', subtype: 'init' }), []);
  assert.deepStrictEqual(traceEventsFor({ type: 'result', subtype: 'success' }), []);
});

test('stringifyToolResult returns a string result as-is', () => {
  assert.strictEqual(stringifyToolResult('plain text'), 'plain text');
});

test('stringifyToolResult returns empty string for null/undefined', () => {
  assert.strictEqual(stringifyToolResult(null), '');
  assert.strictEqual(stringifyToolResult(undefined), '');
});

// ---- wired through a real spawned `claude`, with a fake trace sender -------

test('runClaude emits a trace per stream-json line, bracketed by beginRun/endRun, and leaves the report untouched', async (t) => {
  const trace = fakeTraceSender();
  __setTraceForTest(trace);
  t.after(() => __setTraceForTest(null));

  const out = await runClaude({ promptText: 'any open PRs?', runId: 'r-trace-cli-1' });

  // RT-8: the report itself carries no trace content and is exactly what it
  // would have been with no tracing at all.
  assert.strictEqual(out.status, 'succeeded');
  assert.strictEqual(out.sessionId, 'sess-1');
  assert.match(out.result, /Found one open PR\./);
  assert.strictEqual(Object.prototype.hasOwnProperty.call(out, 'trace'), false);

  assert.deepStrictEqual(trace.calls.beginRun, ['r-trace-cli-1']);
  assert.strictEqual(trace.calls.endRun, 1);
  assert.deepStrictEqual(trace.emitted, [
    { kind: 'thinking', text: 'checking the PR list' },
    { kind: 'tool.start', toolCallId: 'call-1', tool: 'Bash', arguments: '{"command":"gh pr list"}' },
    { kind: 'tool.end', toolCallId: 'call-1', success: true, output: '#482 open' },
    { kind: 'text', text: 'Found one open PR.' },
  ]);
  assert.ok(trace.emitted.every((e) => e.kind !== 'tool.update'), 'no tool.update is ever emitted (D11)');
});
