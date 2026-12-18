'use strict';

// trimReport cuts a completion report to the published bounds
// (docs/contracts/runtime.md#bounds), once, in the host, so no harness
// trims on its own. It never refuses a report and never mutates its input.
//
//   turns[] / toolCalls[]  at most MAX_ENTRIES entries each
//   any string field of an entry  at most MAX_FIELD bytes
//   any number field of an entry  >= 0 (a negative or non-finite value is
//                                  omitted, never reported as zero)
//   status, runtimeContextId, continuity, continuityReason  at most MAX_FIELD bytes
//   result  truncated to MAX_RESULT bytes
//   brief   truncated to MAX_BRIEF bytes

const MAX_ENTRIES = 200;
const MAX_FIELD = 200;
const MAX_RESULT = 2000;
const MAX_BRIEF = 512;

// ARRAY_FIELDS names, per array, exactly the published fields of one entry
// (docs/contracts/runtime.md) and nothing else — an unknown field a harness
// adds is dropped here, the same as the Go host's typed TurnReport and
// ToolCallReport drop it by never having a field for it.
const ARRAY_FIELDS = {
  turns: {
    model: 'string', tokensIn: 'number', tokensOut: 'number',
    cacheReadTokens: 'number', cacheCreationTokens: 'number', stopReason: 'string',
  },
  toolCalls: { tool: 'string', server: 'string', durationMs: 'number', resultBytes: 'number' },
};

/** truncateBytes cuts a string to at most `max` UTF-8 bytes without splitting a character. */
function truncateBytes(s, max) {
  if (typeof s !== 'string' || Buffer.byteLength(s) <= max) return s;
  const buf = Buffer.from(s, 'utf8');
  let end = max;
  // A continuation byte is 0b10xxxxxx; stepping back past them lands on the
  // start of the character the cut would have split.
  while (end > 0 && (buf[end] & 0xc0) === 0x80) end--;
  return buf.subarray(0, end).toString('utf8');
}

/** trimEntry rebuilds one turn or tool call from only its own known fields. */
function trimEntry(entry, fields) {
  if (entry === null || typeof entry !== 'object' || Array.isArray(entry)) return entry;
  const out = {};
  for (const [k, kind] of Object.entries(fields)) {
    const v = entry[k];
    if (kind === 'string' && typeof v === 'string') out[k] = truncateBytes(v, MAX_FIELD);
    else if (kind === 'number' && typeof v === 'number' && Number.isFinite(v) && v >= 0) out[k] = v;
  }
  return out;
}

function trimReport(report) {
  if (report === null || typeof report !== 'object' || Array.isArray(report)) return report;
  const out = { ...report };
  for (const [name, fields] of Object.entries(ARRAY_FIELDS)) {
    if (Array.isArray(out[name])) out[name] = out[name].slice(0, MAX_ENTRIES).map((e) => trimEntry(e, fields));
  }
  for (const k of ['status', 'runtimeContextId', 'continuity', 'continuityReason']) {
    out[k] = truncateBytes(out[k], MAX_FIELD);
    if (out[k] === undefined) delete out[k];
  }
  out.result = truncateBytes(out.result, MAX_RESULT);
  out.brief = truncateBytes(out.brief, MAX_BRIEF);
  for (const k of ['result', 'brief']) if (out[k] === undefined) delete out[k];
  return out;
}

module.exports = { trimReport, truncateBytes, MAX_ENTRIES, MAX_FIELD, MAX_RESULT, MAX_BRIEF };
