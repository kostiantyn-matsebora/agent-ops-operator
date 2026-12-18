// cd runtime-copilot && node --test
//
// The startup validation exit(1) branches (missing credential, bad
// COPILOT_PROVIDER_JSON) only run when this file IS the process entry point
// (require.main === module), so they cannot be reached by requiring the
// module like every other test file here. Each is exercised as a real
// subprocess of the compiled test file itself — the standard os/exec
// "crasher" pattern — asserting its exit code and stderr, rather than
// mocking the exit away.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { execFileSync } = require('child_process');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

const RUNTIME = path.join(__dirname, 'runtime.js');

function runMain(env) {
  try {
    const stdout = execFileSync(process.execPath, [RUNTIME], {
      env: { ...process.env, ...env },
      stdio: 'pipe',
      timeout: 2000,
    });
    return { code: 0, stdout: String(stdout), stderr: '' };
  } catch (e) {
    return { code: e.status, stdout: String(e.stdout || ''), stderr: String(e.stderr || '') };
  }
}

test('main entry exits 1 when no credential is configured', () => {
  const { code, stderr } = runMain({ COPILOT_GITHUB_TOKEN: '', COPILOT_PROVIDER_JSON: '' });
  assert.strictEqual(code, 1);
  assert.match(stderr, /COPILOT_GITHUB_TOKEN is required/);
});

test('main entry exits 1 when COPILOT_PROVIDER_JSON is not valid JSON', () => {
  const { code, stderr } = runMain({ COPILOT_GITHUB_TOKEN: '', COPILOT_PROVIDER_JSON: '{not-json' });
  assert.strictEqual(code, 1);
  assert.match(stderr, /COPILOT_PROVIDER_JSON is not JSON/);
});

test('the process serves its run API on RUN_API_ADDR, becomes ready, and exits 0 on /shutdown', async () => {
  // Exercises the real entrypoint end to end without the Copilot SDK: the
  // harness is ready once its state directory exists, and the host's own
  // /shutdown ends the process (the input-consumer's idle exit).
  const { spawnRuntime } = require('./test/spawn-runtime');
  const { child, out, exited, listening } = spawnRuntime({
    COPILOT_GITHUB_TOKEN: 'test-token',
    HOME: tmp('agentops-copilot-run-home-'),
    WORKSPACE: tmp('agentops-copilot-run-ws-'),
  });
  try {
    const port = await listening;
    let ready;
    for (let i = 0; i < 100 && ready !== 200; i++) {
      ready = (await fetch(`http://127.0.0.1:${port}/ready`)).status;
      if (ready !== 200) await new Promise((r) => setTimeout(r, 20));
    }
    assert.strictEqual(ready, 200);
    assert.strictEqual((await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' })).status, 200);
    assert.strictEqual(await exited, 0);
    assert.doesNotMatch(out.stdout + out.stderr, /idle TTL/);
  } finally {
    child.kill();
  }
});

test('the process refuses a non-loopback RUN_API_ADDR and exits 1', async () => {
  const { spawnRuntime } = require('./test/spawn-runtime');
  const { out, exited, listening } = spawnRuntime({
    COPILOT_GITHUB_TOKEN: 'test-token',
    HOME: tmp('agentops-copilot-bad-home-'),
    WORKSPACE: tmp('agentops-copilot-bad-ws-'),
    RUN_API_ADDR: '0.0.0.0:0',
  });
  listening.catch(() => {});
  assert.strictEqual(await exited, 1);
  assert.match(out.stderr, /not loopback/);
});
