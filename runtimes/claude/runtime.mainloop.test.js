// cd runtimes/claude && node --test *.test.js
//
// Exercises the entry point itself — the one piece of runtime.js that only
// runs when the file is the process entry point (`require.main === module`),
// so it cannot be reached by requiring the module like every other test file
// here. Each test spawns `node runtime.js` for real, serving its run API on a
// kernel-chosen loopback port. None drives a unit through the SDK (so none
// needs it installed): a unit through the SDK is driven in-process, with
// query() substituted via runtime.js's __setQueryForTest seam, in
// runtime.harness.test.js.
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

function env() {
  return { HOME: tmp('agentops-mainloop-home-'), WORKSPACE: tmp('agentops-mainloop-ws-') };
}

test('the process serves the run API, answers ready, reports a unit, and POST /shutdown exits 0', async () => {
  const { out, exited, listening } = spawnRuntime(env());
  const port = await listening;
  await waitReady(port);

  // A unit with no prompt fails before any session opens: the whole path
  // through the host, minus the SDK.
  const accepted = await startRun(port, 'run-main-1', { runId: 'run-main-1' });
  assert.strictEqual(accepted.status, 202);
  assert.strictEqual(accepted.headers.get('location'), '/run/run-main-1');
  const status = await awaitRun(port, 'run-main-1');
  assert.strictEqual(status.state, 'completed');
  assert.deepStrictEqual(status.report, { runId: 'run-main-1', status: 'failed', result: 'empty prompt' });

  assert.strictEqual((await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' })).status, 200);
  assert.strictEqual(await exited, 0, out.stderr);
});

test('run directly with a non-loopback RUN_API_ADDR, the process refuses to start', async () => {
  const { out, exited, listening } = spawnRuntime({ ...env(), RUN_API_ADDR: '0.0.0.0:8090' });
  listening.catch(() => {}); // it never listens: that is the point
  assert.strictEqual(await exited, 1);
  assert.match(out.stderr, /not loopback/);
});
