// cd runtimes/claude && node --test *.test.js
//
// openspec/changes/runtime-trace, tasks.md 3.3 — traceEventsFor (the pure
// read of one SDK message) and its wiring through executeUnit via a fake
// query() and a fake trace sender (__setTraceForTest), with no real network
// and no real SDK ever touched. RT-8 (report/reply unchanged) is proven
// here directly, not just by the untouched suites continuing to pass.
'use strict';

const test = require('node:test');
const assert = require('node:assert');

const {
  traceEventsFor, stringifyToolResult,
  __setQueryForTest, __setTraceForTest, __getLiveSessionForTest, __resetLiveSessionForTest,
  executeUnit,
} = require('./runtime');

// ---- traceEventsFor, a pure read of one SDK message -------------------------

test('traceEventsFor emits text for a complete text content block', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'text', text: 'hello' }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'text', text: 'hello' }]);
});

test('traceEventsFor emits thinking for a thinking content block, reading the SDK\'s own `thinking` field', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'thinking', thinking: 'let me check', signature: 'sig' }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'thinking', text: 'let me check' }]);
});

test('traceEventsFor emits tool.start for a tool_use block, with the input stringified as arguments', () => {
  const ev = { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'call-1', name: 'Bash', input: { command: 'ls' } }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'tool.start', toolCallId: 'call-1', tool: 'Bash', arguments: '{"command":"ls"}' }]);
});

test('traceEventsFor emits one event per content block, in order, for a mixed assistant message', () => {
  const ev = {
    type: 'assistant',
    message: {
      content: [
        { type: 'thinking', thinking: 'planning' },
        { type: 'text', text: 'about to run a command' },
        { type: 'tool_use', id: 'call-2', name: 'Read', input: { path: '/x' } },
      ],
    },
  };
  assert.deepStrictEqual(traceEventsFor(ev), [
    { kind: 'thinking', text: 'planning' },
    { kind: 'text', text: 'about to run a command' },
    { kind: 'tool.start', toolCallId: 'call-2', tool: 'Read', arguments: '{"path":"/x"}' },
  ]);
});

test('traceEventsFor emits tool.end for a tool_result block on a user-role message', () => {
  const ev = { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'call-1', content: 'ok', is_error: false }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'tool.end', toolCallId: 'call-1', success: true, output: 'ok' }]);
});

test('traceEventsFor reports success:false for a failed tool_result', () => {
  const ev = { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'call-1', content: 'denied', is_error: true }] } };
  assert.deepStrictEqual(traceEventsFor(ev), [{ kind: 'tool.end', toolCallId: 'call-1', success: false, output: 'denied' }]);
});

test('traceEventsFor ignores system/result events — no kind is synthesized for them', () => {
  assert.deepStrictEqual(traceEventsFor({ type: 'system', subtype: 'init' }), []);
  assert.deepStrictEqual(traceEventsFor({ type: 'result', subtype: 'success' }), []);
});

test('traceEventsFor never produces a tool.update — this runtime requests no partial/streaming messages (D11)', () => {
  // Even a hand-built event claiming that shape must not leak through — the
  // function recognises only the block types the SDK actually sends on a
  // complete assistant/user message.
  const ev = { type: 'assistant', message: { content: [{ type: 'tool_use_delta', id: 'call-1' }] } };
  assert.deepStrictEqual(traceEventsFor(ev), []);
});

test('traceEventsFor tolerates an assistant/user message with no content at all', () => {
  assert.deepStrictEqual(traceEventsFor({ type: 'assistant' }), []);
  assert.deepStrictEqual(traceEventsFor({ type: 'user' }), []);
});

// ---- stringifyToolResult -----------------------------------------------------

test('stringifyToolResult returns a string result as-is', () => {
  assert.strictEqual(stringifyToolResult('plain text'), 'plain text');
});

test('stringifyToolResult joins an array of content blocks\' text', () => {
  assert.strictEqual(stringifyToolResult([{ type: 'text', text: 'a' }, { type: 'text', text: 'b' }]), 'ab');
});

test('stringifyToolResult renders a non-text block as JSON', () => {
  assert.strictEqual(stringifyToolResult([{ type: 'image', source: { x: 1 } }]), JSON.stringify({ type: 'image', source: { x: 1 } }));
});

test('stringifyToolResult returns empty string for null/undefined', () => {
  assert.strictEqual(stringifyToolResult(null), '');
  assert.strictEqual(stringifyToolResult(undefined), '');
});

// ---- wired through executeUnit, with a fake query() and a fake trace sender -

function makeFakeQuery(events) {
  const queue = events.slice();
  const sessions = [];
  function fakeQuery({ options } = {}) {
    const session = { closed: false, options };
    sessions.push(session);
    return {
      async next() {
        if (!queue.length) return { value: undefined, done: true };
        return { value: queue.shift(), done: false };
      },
      async close() { session.closed = true; },
      async interrupt() {},
    };
  }
  fakeQuery.sessions = sessions;
  return fakeQuery;
}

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

function freshSession(t) {
  __resetLiveSessionForTest();
  t.after(() => __resetLiveSessionForTest());
}

test('executeUnit emits a trace per content block, bracketed by beginRun/endRun, and leaves the report untouched', async (t) => {
  freshSession(t);
  const events = [
    { type: 'assistant', message: { content: [{ type: 'thinking', thinking: 'checking the PR list' }] } },
    { type: 'assistant', message: { content: [{ type: 'tool_use', id: 'call-1', name: 'Bash', input: { command: 'gh pr list' } }] } },
    { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'call-1', content: '#482 open', is_error: false }] } },
    { type: 'assistant', message: { content: [{ type: 'text', text: 'Found one open PR.' }] } },
    { type: 'result', subtype: 'success', num_turns: 1, duration_ms: 5, result: 'Found one open PR.', is_error: false, session_id: 'sess-1' },
  ];
  __setQueryForTest(makeFakeQuery(events));
  const trace = fakeTraceSender();
  __setTraceForTest(trace);
  t.after(() => __setTraceForTest(null));

  const out = await executeUnit({ runId: 'r-trace-1', promptText: 'any open PRs?' });

  // RT-8: the report itself carries no trace content and is exactly what it
  // would have been with no tracing at all.
  assert.strictEqual(out.status, 'succeeded');
  assert.strictEqual(out.sessionId, 'sess-1');
  assert.match(out.result, /Found one open PR\./);
  assert.strictEqual(Object.prototype.hasOwnProperty.call(out, 'trace'), false);

  assert.deepStrictEqual(trace.calls.beginRun, ['r-trace-1']);
  assert.strictEqual(trace.calls.endRun, 1);
  assert.deepStrictEqual(trace.emitted, [
    { kind: 'thinking', text: 'checking the PR list' },
    { kind: 'tool.start', toolCallId: 'call-1', tool: 'Bash', arguments: '{"command":"gh pr list"}' },
    { kind: 'tool.end', toolCallId: 'call-1', success: true, output: '#482 open' },
    { kind: 'text', text: 'Found one open PR.' },
  ]);
  assert.ok(trace.emitted.every((e) => e.kind !== 'tool.update'), 'no tool.update is ever emitted (D11)');
});

test('executeUnit still ends the run\'s trace on an unrecoverable session failure', async (t) => {
  freshSession(t);
  // An empty event list (the generator ends with no result) is the
  // "endedUnexpectedly" path in runTurnOnLiveSession — unrecoverable.
  __setQueryForTest(makeFakeQuery([]));
  const trace = fakeTraceSender();
  __setTraceForTest(trace);
  t.after(() => __setTraceForTest(null));

  const out = await executeUnit({ runId: 'r-trace-2', promptText: 'hi' });
  assert.strictEqual(out.status, 'failed');
  assert.deepStrictEqual(trace.calls.beginRun, ['r-trace-2']);
  assert.strictEqual(trace.calls.endRun, 1, 'endRun still runs on the unrecoverable-failure early return (finally)');
});
