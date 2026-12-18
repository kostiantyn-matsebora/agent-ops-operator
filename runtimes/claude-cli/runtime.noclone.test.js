// cd runtime-claude && node --test
//
// multi-repo-workspace: cloning left every runtime for the `workspace-sync`
// init container. This runtime now receives an already-populated WORKSPACE
// and must perform no clone of its own and invoke no git command — replaces
// the old runtime.gitclone.test.js/runtime.httpsenv.test.js/
// runtime.sshenv.test.js/runtime.syncfail.test.js, which exercised the
// clone this file deleted.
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

test('runtime.js exports no clone-related function anymore — cloning left the runtime', () => {
  const mod = require('./runtime');
  for (const name of ['gitEnv', 'repoURL', 'run', 'clearDir', 'syncRepo']) {
    assert.strictEqual(name in mod, false, `${name} must not exist on the module`);
  }
});

// A real end-to-end run through the run API (not a require()'d unit
// test): a `git` on PATH that must never be invoked, a `claude` that
// stands in for the real CLI, and a workspace whose contents must survive
// untouched — populating WORKSPACE is workspace-sync's job now, never this
// process's.
test('the harness never touches the workspace contents or invokes git, end to end', async () => {
  const workspace = tmp('agentops-noclone-ws-');
  fs.writeFileSync(path.join(workspace, 'marker.txt'), 'populated by workspace-sync');

  const binDir = tmp('agentops-noclone-bin-');
  fs.writeFileSync(
    path.join(binDir, 'git'),
    '#!/bin/sh\necho "git invoked despite workspace-sync owning the clone" 1>&2\nexit 1\n',
    { mode: 0o755 },
  );
  fs.writeFileSync(
    path.join(binDir, 'claude'),
    '#!/bin/sh\necho \'{"type":"result","subtype":"success","num_turns":1,"duration_ms":1,"result":"ok","session_id":"sess-noclone"}\'\nexit 0\n',
    { mode: 0o755 },
  );

  const { out, exited, listening } = spawnRuntime({
    PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
    HOME: tmp('agentops-noclone-home-'),
    WORKSPACE: workspace,
  });
  const port = await listening;
  await waitReady(port);
  await startRun(port, 'run-noclone-1', { runId: 'run-noclone-1', promptText: 'hello' });
  const status = await awaitRun(port, 'run-noclone-1');
  assert.strictEqual(status.report.status, 'succeeded');
  await fetch(`http://127.0.0.1:${port}/shutdown`, { method: 'POST' });
  await exited;

  assert.strictEqual(
    fs.readFileSync(path.join(workspace, 'marker.txt'), 'utf8'),
    'populated by workspace-sync',
    'the workspace is never cleared or re-synced by this process',
  );
  assert.ok(!out.stderr.includes('git invoked'), `git must never run from this process, got stderr: ${out.stderr}`);
});
