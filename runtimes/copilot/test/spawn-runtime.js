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

module.exports = { spawnRuntime, RUNTIME };
