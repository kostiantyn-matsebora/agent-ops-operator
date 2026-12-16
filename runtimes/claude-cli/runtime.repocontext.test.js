// cd runtime-claude && node --test
//
// member-shared-workspace (RT-5): unit.repoContext === 'omit' must reach the
// spawned `claude` invocation as `--setting-sources ''`, and must leave the
// member's own named agent declaration (agent/agentFile) untouched — that
// definition is read by THIS runtime's own code (tools.js), never by the
// CLI's setting-source auto-discovery, so suppressing repository context
// must not suppress it. A fake `claude` script on PATH echoes its own argv
// to stderr, the same interception pattern runtime.startdir.test.js uses for
// cwd, since that is the only way to see what spawn() actually passed.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

const WORKSPACE = tmp('agentops-repocontext-ws-');

const binDir = tmp('agentops-repocontext-bin-');
fs.writeFileSync(
  path.join(binDir, 'claude'),
  '#!/bin/sh\necho "ARGV:$@" 1>&2\necho \'{"type":"result","subtype":"success","num_turns":1,"duration_ms":1,"result":"ok","session_id":"sess-repocontext"}\'\nexit 0\n',
  { mode: 0o755 },
);
process.env.PATH = `${binDir}${path.delimiter}${process.env.PATH}`;
process.env.CONTROL_URL = 'http://127.0.0.1:1';
process.env.CONVO_ID = 'conv-repocontext';
process.env.WORKSPACE = WORKSPACE;
process.env.HOME = tmp('agentops-repocontext-home-');

const { runClaude } = require('./runtime');

// Intercepts this process's own stderr for the duration of one call — the
// fake claude script's `echo ... 1>&2` is the only way to observe the argv
// spawn() actually used, same technique runtime.startdir.test.js uses for cwd.
async function captureStderr(fn) {
  let captured = '';
  const realWrite = process.stderr.write.bind(process.stderr);
  process.stderr.write = (chunk, ...rest) => { captured += chunk; return realWrite(chunk, ...rest); };
  try {
    await fn();
  } finally {
    process.stderr.write = realWrite;
  }
  return captured;
}

test('repoContext omit adds --setting-sources \'\' to the spawned argv', async () => {
  const captured = await captureStderr(async () => {
    const out = await runClaude({ promptText: 'hi', runId: 'r-omit', repoContext: 'omit' });
    assert.strictEqual(out.status, 'succeeded');
  });
  assert.match(captured, /ARGV:.*--setting-sources\s+/, `expected --setting-sources in argv, got: ${captured}`);
});

test('repoContext absent never adds --setting-sources to the spawned argv', async () => {
  const captured = await captureStderr(async () => {
    const out = await runClaude({ promptText: 'hi', runId: 'r-absent' });
    assert.strictEqual(out.status, 'succeeded');
  });
  assert.doesNotMatch(captured, /--setting-sources/, `expected no --setting-sources, got: ${captured}`);
});

test('repoContext load never adds --setting-sources to the spawned argv', async () => {
  const captured = await captureStderr(async () => {
    const out = await runClaude({ promptText: 'hi', runId: 'r-load', repoContext: 'load' });
    assert.strictEqual(out.status, 'succeeded');
  });
  assert.doesNotMatch(captured, /--setting-sources/, `expected no --setting-sources, got: ${captured}`);
});

// RT-5: the named agent definition is the member's OWN identity, read by
// this runtime's own code, never by CLI setting-source discovery — omitting
// repository context must not touch it. agentFile declares Read, the
// workspace-resolved `agent` name contradicts it with Bash — if omit somehow
// defeated the agentFile read, the composed allowlist would carry Bash.
test('repoContext omit leaves the named agent definition\'s own tool declaration unaffected', async () => {
  fs.mkdirSync(path.join(WORKSPACE, '.claude', 'agents'), { recursive: true });
  fs.writeFileSync(path.join(WORKSPACE, '.claude', 'agents', 'k8s-ops.md'), '---\ntools: Bash\n---\n');
  const agentFileDir = fs.mkdtempSync(path.join(WORKSPACE, 'other-repo-'));
  const agentFile = path.join(agentFileDir, 'other-repo-agent.md');
  fs.writeFileSync(agentFile, '---\ntools: Read\n---\n');

  const lines = [];
  const realLog = console.log;
  console.log = (...args) => lines.push(args.join(' '));
  let out;
  try {
    out = await runClaude({ promptText: 'hi', runId: 'r-omit-agent', agent: 'k8s-ops', agentFile, repoContext: 'omit' });
  } finally {
    console.log = realLog;
  }
  assert.strictEqual(out.status, 'succeeded');
  assert.ok(
    lines.some((l) => l.includes('tools agent=') && l.includes('declared=1') && l.includes('-> Read')),
    `expected agentFile's own Read declaration to still apply under omit, got: ${lines.join(' | ')}`,
  );
});
