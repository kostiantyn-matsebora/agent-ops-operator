'use strict';

// Spawns runtime.js as a real process serving its run API on a kernel-chosen
// loopback port, and resolves once it has said which.

const { spawn } = require('node:child_process');
const path = require('node:path');

const RUNTIME = path.join(__dirname, '..', 'runtime.js');

function spawnRuntime(env) {
  const child = spawn(process.execPath, [RUNTIME], {
    env: { ...process.env, RUN_API_ADDR: '127.0.0.1:0', ...env },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const out = { stdout: '', stderr: '' };
  child.stdout.on('data', (c) => { out.stdout += c; });
  child.stderr.on('data', (c) => { out.stderr += c; });
  const exited = new Promise((resolve) => child.once('exit', resolve));
  const listening = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`runtime never listened: ${out.stdout}${out.stderr}`)), 10000);
    const poll = setInterval(() => {
      const m = /run API on 127\.0\.0\.1:(\d+)/.exec(out.stdout);
      if (m) { clearTimeout(timer); clearInterval(poll); resolve(Number(m[1])); }
    }, 20);
    void exited.then(() => { clearTimeout(timer); clearInterval(poll); reject(new Error(`runtime exited early: ${out.stdout}${out.stderr}`)); });
  });
  return { child, out, exited, listening };
}

/** waitReady polls GET /ready until the harness answers 200. */
async function waitReady(port) {
  for (let i = 0; i < 200; i++) {
    const r = await fetch(`http://127.0.0.1:${port}/ready`);
    if (r.status === 200) return;
    await new Promise((res) => setTimeout(res, 20));
  }
  throw new Error('GET /ready never answered 200');
}

/** startRun POSTs one unit to the run API and returns the response. */
function startRun(port, runId, unit) {
  return fetch(`http://127.0.0.1:${port}/run`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ runId, unit }),
  });
}

/** awaitRun polls GET /run/<id> until it leaves `running`, and returns the status body. */
async function awaitRun(port, runId, timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const body = await (await fetch(`http://127.0.0.1:${port}/run/${encodeURIComponent(runId)}`)).json();
    if (body.state !== 'running') return body;
    if (Date.now() > deadline) throw new Error(`run ${runId} still running after ${timeoutMs}ms`);
    await new Promise((res) => setTimeout(res, 25));
  }
}

module.exports = { spawnRuntime, RUNTIME, waitReady, startRun, awaitRun };
