// cd runtimes/pi && node --test *.test.js
//
// The startup validation exit(1) branches (LC-4: missing credential, missing
// model, a run API address that is not loopback) only run when this file IS
// the process entry point (require.main === module), so they cannot be
// reached by requiring the module like every other test file here. Each is
// exercised as a real subprocess of runtime.js itself — the standard
// os/exec "crasher" pattern — asserting its exit code and stderr, rather
// than mocking the exit away.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { execFileSync } = require('child_process');
const { spawnRuntime, RUNTIME } = require('./test/spawn-runtime');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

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
  const { code, stderr } = runMain({ PI_API_KEY: '', PI_MODEL: 'fake-model' });
  assert.strictEqual(code, 1);
  assert.match(stderr, /PI_API_KEY is required/);
});

test('main entry exits 1 when no model is configured', () => {
  const { code, stderr } = runMain({ PI_API_KEY: 'x', PI_MODEL: '' });
  assert.strictEqual(code, 1);
  assert.match(stderr, /PI_MODEL is required/);
});

test('main entry exits 1 when RUN_API_ADDR is not loopback', () => {
  const { code, stderr } = runMain({ PI_API_KEY: 'x', PI_MODEL: 'fake-model', RUN_API_ADDR: '0.0.0.0:8090' });
  assert.strictEqual(code, 1);
  assert.match(stderr, /not loopback/);
});

function harnessEnv(prefix) {
  return {
    PI_API_KEY: 'test-key',
    PI_MODEL: 'fake-model',
    HOME: tmp(`${prefix}-home-`),
    WORKSPACE: tmp(`${prefix}-ws-`),
  };
}

test('the process serves the run API, answers ready, and POST /shutdown exits 0', async () => {
  const { out, exited, listening } = spawnRuntime(harnessEnv('agentops-pi-serve'));
  const port = await listening;
  let ready;
  for (let i = 0; i < 100 && !ready; i++) {
    const r = await fetch(`http://127.0.0.1:${port}/ready`);
    if (r.status === 200) ready = true; else await new Promise((res) => setTimeout(res, 20));
  }
  assert.ok(ready, 'GET /ready never answered 200');
  assert.strictEqual((await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' })).status, 200);
  assert.strictEqual(await exited, 0, out.stderr);
});

test('SIGTERM exits 0 promptly through its own handler (LC-5)', async () => {
  const { child, out, exited, listening } = spawnRuntime(harnessEnv('agentops-pi-sigterm'));
  await listening;
  child.kill('SIGTERM');
  assert.strictEqual(await exited, 0);
  assert.match(out.stdout, /SIGTERM — exiting/);
});
