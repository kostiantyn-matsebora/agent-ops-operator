// cd runtimes/copilot && node --test
//
// multi-repo-workspace moved cloning into the `workspace-sync` init
// container — this runtime's own bootstrap must clone nothing, read no
// REPO_URL/REPO_REF/GIT_* var, and hold no git credential. Proven the same
// way runtime-claude/runtime-claude-cli's own noclone tests prove it: a
// fake `git` placed first on PATH that fails loudly if ever invoked, and a
// sentinel file already in the workspace that must survive untouched,
// driven through a real subprocess of the compiled entrypoint rather than
// a mock.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnRuntime } = require('./test/spawn-runtime');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

// A fake `git` that records it ran and fails loudly — this runtime's own
// startup must never reach it.
function installFakeGit(binDir) {
  const marker = path.join(binDir, 'git-invoked');
  const script = path.join(binDir, 'git');
  fs.writeFileSync(script, `#!/bin/sh\necho "git invoked: $@" >> "${marker}"\nexit 1\n`);
  fs.chmodSync(script, 0o755);
  return marker;
}

test('module exports no clone/repo function — cloning is not this runtime\'s job', () => {
  const mod = require('./runtime');
  for (const name of ['gitEnv', 'repoURL', 'run', 'clearDir', 'syncRepo']) {
    assert.strictEqual(mod[name], undefined, `runtime.js still exports ${name}`);
  }
});

test('the runtime clones nothing on startup — a fake git on PATH is never invoked, and the pre-populated workspace survives untouched', async () => {
  const bin = tmp('agentops-copilot-noclone-bin-');
  const gitMarker = installFakeGit(bin);
  const workspace = tmp('agentops-copilot-noclone-ws-');
  const sentinel = path.join(workspace, 'already-here.txt');
  fs.writeFileSync(sentinel, 'workspace-sync put this here');

  // Start the real entrypoint, let it serve its run API and become ready,
  // then end it through the host's own /shutdown: a real exit event, no
  // fixed-duration kill.
  const { child, exited, listening } = spawnRuntime({
    PATH: `${bin}:${process.env.PATH}`,
    COPILOT_GITHUB_TOKEN: 'test-token',
    HOME: tmp('agentops-copilot-noclone-home-'),
    WORKSPACE: workspace,
  });
  try {
    const port = await listening;
    let ready;
    for (let i = 0; i < 100 && ready !== 200; i++) {
      ready = (await fetch(`http://127.0.0.1:${port}/ready`)).status;
      if (ready !== 200) await new Promise((r) => setTimeout(r, 20));
    }
    assert.strictEqual(ready, 200);
    await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' });
    assert.strictEqual(await exited, 0);
  } finally {
    child.kill();
  }
  assert.strictEqual(fs.existsSync(gitMarker), false, 'the runtime invoked git on startup');
  assert.strictEqual(fs.readFileSync(sentinel, 'utf8'), 'workspace-sync put this here');
});
