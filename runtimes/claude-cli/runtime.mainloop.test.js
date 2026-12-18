// cd runtimes/claude-cli && node --test *.test.js
//
// Exercises the entry point itself — the one piece of runtime.js that only
// runs when the file is the process entry point (`require.main === module`),
// so it cannot be reached by requiring the module like every other test file
// here. Each test spawns `node runtime.js` for real, serving its run API on a
// kernel-chosen loopback port, with a real fake `claude` binary on PATH: the
// actual ready -> run -> report cycle, end to end, no mocking of runtime.js.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnRuntime, waitReady, startRun, awaitRun } = require('./test/spawn-runtime');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

const FAKE_CLAUDE = `#!/bin/sh
case "$FAKE_MODE" in
  hang)
    echo $$ > "$FAKE_PID_FILE"
    # exec, so the pid recorded above IS the process a cancel has to stop.
    exec sleep 60
    ;;
  *)
    echo '{"type":"result","subtype":"success","num_turns":1,"duration_ms":1,"result":"ok from the harness","session_id":"sess-main"}'
    exit 0
    ;;
esac
`;
const binDir = tmp('agentops-mainloop-bin-');
fs.writeFileSync(path.join(binDir, 'claude'), FAKE_CLAUDE, { mode: 0o755 });

function env(extra = {}) {
  return {
    PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
    HOME: tmp('agentops-mainloop-home-'),
    WORKSPACE: tmp('agentops-mainloop-ws-'),
    ...extra,
  };
}

const alive = (pid) => { try { process.kill(pid, 0); return true; } catch { return false; } };

async function untilDead(pid, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  while (alive(pid) && Date.now() < deadline) await new Promise((r) => setTimeout(r, 50));
  return !alive(pid);
}

async function untilFile(file) {
  for (let i = 0; i < 200 && !fs.existsSync(file); i++) await new Promise((r) => setTimeout(r, 25));
  return fs.readFileSync(file, 'utf8').trim();
}

test('the process serves the run API, runs a unit and reports it, and POST /shutdown exits 0', async () => {
  const { out, exited, listening } = spawnRuntime(env());
  const port = await listening;
  await waitReady(port);

  const accepted = await startRun(port, 'run-main-1', { runId: 'run-main-1', promptText: 'hello' });
  assert.strictEqual(accepted.status, 202);
  assert.strictEqual(accepted.headers.get('location'), '/run/run-main-1');

  const status = await awaitRun(port, 'run-main-1');
  assert.strictEqual(status.state, 'completed');
  const done = status.report;
  assert.strictEqual(done.runId, 'run-main-1');
  assert.strictEqual(done.status, 'succeeded');
  assert.match(done.result, /ok from the harness/);
  assert.strictEqual(done.continuity, 'new');
  // Reported under BOTH the current and the retired handle name, for one release.
  assert.strictEqual(done.runtimeContextId, 'sess-main');
  assert.strictEqual(done.sessionId, 'sess-main');

  assert.strictEqual((await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' })).status, 200);
  assert.strictEqual(await exited, 0, out.stderr);
  assert.strictEqual(out.stderr, '', `runtime.js wrote to stderr: ${out.stderr}`);
});

test('run directly with a non-loopback RUN_API_ADDR, the process refuses to start', async () => {
  const { out, exited, listening } = spawnRuntime(env({ RUN_API_ADDR: '0.0.0.0:8090' }));
  listening.catch(() => {}); // it never listens: that is the point
  assert.strictEqual(await exited, 1);
  assert.match(out.stderr, /not loopback/);
});

test('a cancel stops the spawned CLI and the run ends failed, reason cancelled', async () => {
  const pidFile = path.join(tmp('agentops-mainloop-pid-'), 'pid');
  const { exited, listening } = spawnRuntime(env({ FAKE_MODE: 'hang', FAKE_PID_FILE: pidFile }));
  const port = await listening;
  await waitReady(port);
  await startRun(port, 'run-hang', { runId: 'run-hang', promptText: 'hello' });
  const pid = Number(await untilFile(pidFile));
  assert.ok(alive(pid), 'the CLI is running');

  const cancel = await fetch(`http://127.0.0.1:${port}/run/run-hang/cancel`, { method: 'POST' });
  assert.strictEqual(cancel.status, 202);
  assert.strictEqual((await awaitRun(port, 'run-hang')).reason, 'cancelled');
  assert.ok(await untilDead(pid, 3000), 'the spawned CLI was terminated by the cancel');

  await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' });
  assert.strictEqual(await exited, 0);
});
