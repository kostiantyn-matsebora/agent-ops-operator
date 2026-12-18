// cd runtimes/host/node && node --test host.test.js trim.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { trimReport, truncateBytes, MAX_ENTRIES, MAX_FIELD, MAX_RESULT, MAX_BRIEF } = require('./trim');

test('bounds are the published ones', () => {
  assert.deepStrictEqual([MAX_ENTRIES, MAX_FIELD, MAX_RESULT, MAX_BRIEF], [200, 200, 2000, 512]);
});

test('turns and toolCalls are cut to 200 entries each', () => {
  const many = Array.from({ length: MAX_ENTRIES + 7 }, (_, i) => ({ model: `m${i}` }));
  const out = trimReport({ status: 'succeeded', turns: many, toolCalls: many });
  assert.strictEqual(out.turns.length, MAX_ENTRIES);
  assert.strictEqual(out.toolCalls.length, MAX_ENTRIES);
  assert.strictEqual(out.turns[0].model, 'm0');
});

test('a string field of an entry is cut to 200 bytes on a character boundary', () => {
  const out = trimReport({ turns: [{ model: 'é'.repeat(150) }], toolCalls: [{ tool: 'a'.repeat(300) }] });
  assert.ok(Buffer.byteLength(out.turns[0].model) <= MAX_FIELD);
  assert.strictEqual(out.turns[0].model, 'é'.repeat(100));
  assert.strictEqual(out.toolCalls[0].tool.length, MAX_FIELD);
  assert.ok(!out.turns[0].model.includes('\ufffd'));
});

test('a negative or non-finite number is omitted, zero is kept', () => {
  const out = trimReport({ turns: [{ tokensIn: -1, tokensOut: 0 }] });
  assert.deepStrictEqual(out.turns[0], { tokensOut: 0 });
});

test('a field this host does not know is dropped, even sent by a harness', () => {
  const out = trimReport({ turns: [{ model: 'm', ok: true }] });
  assert.deepStrictEqual(out.turns[0], { model: 'm' });
});

test('a non-object entry is dropped, never passed through untrimmed', () => {
  const out = trimReport({ turns: [{ model: 'm' }, 'x'.repeat(10000), 42, ['nested'], null] });
  assert.deepStrictEqual(out.turns, [{ model: 'm' }]);
});

test('cacheReadTokens and cacheCreationTokens are kept, published fields', () => {
  const out = trimReport({ turns: [{ cacheReadTokens: 5, cacheCreationTokens: 3 }] });
  assert.deepStrictEqual(out.turns[0], { cacheReadTokens: 5, cacheCreationTokens: 3 });
});

test('result is cut to 2000 bytes and brief to 512, never refused', () => {
  const out = trimReport({ result: 'r'.repeat(5000), brief: 'b'.repeat(900) });
  assert.strictEqual(Buffer.byteLength(out.result), MAX_RESULT);
  assert.strictEqual(Buffer.byteLength(out.brief), MAX_BRIEF);
});

test('result and brief inside the bounds pass through unchanged, absent stay absent', () => {
  const out = trimReport({ result: 'ok', status: 'succeeded' });
  assert.deepStrictEqual(out, { result: 'ok', status: 'succeeded' });
  assert.ok(!('brief' in out));
});

test('every other field passes through and the input is not mutated', () => {
  const input = { status: 'failed', exitCode: 1, runtimeContextId: 'c', turns: [{ model: 'x'.repeat(300) }] };
  const out = trimReport(input);
  assert.strictEqual(out.exitCode, 1);
  assert.strictEqual(out.runtimeContextId, 'c');
  assert.strictEqual(input.turns[0].model.length, 300);
  assert.notStrictEqual(out, input);
});

test('an array that is absent stays absent, and a non-object report is returned as is', () => {
  assert.ok(!('turns' in trimReport({ status: 'succeeded' })));
  assert.strictEqual(trimReport(null), null);
  assert.strictEqual(trimReport('x'), 'x');
});

test('truncateBytes leaves a short or non-string value alone', () => {
  assert.strictEqual(truncateBytes('abc', 10), 'abc');
  assert.strictEqual(truncateBytes(undefined, 10), undefined);
  assert.strictEqual(truncateBytes('日本語', 4), '日');
});

test('the report’s own top-level string fields carry no bound and pass through', () => {
  const long = 'x'.repeat(209);
  const out = trimReport({ status: long, runtimeContextId: long, continuity: long, continuityReason: long });
  for (const k of ['status', 'runtimeContextId', 'continuity', 'continuityReason']) assert.strictEqual(out[k].length, 209, k);
});
