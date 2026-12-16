// cd runtimes/copilot && node --test
//
// member-shared-workspace: an agents[] entry's repoContext (load/omit) rides
// the work unit only when `omit` (docs/contracts/runtime.md's RT-5/RT-5.1).
// This runtime's vendor client already opens with mode: 'empty' (see
// runtime.js's getClient doc comment) -- no session telemetry, no
// cross-session store, no skills, no memory, custom instructions skipped --
// and sessionConfig additionally states skipCustomInstructions: true and
// enableConfigDiscovery: false on every session. None of that is conditioned
// on the unit, today or ever: there is no "load" state to turn off for
// `omit` to toggle. This runtime conforms to repoContext: omit (and to
// repoContext: load) BY CONSTRUCTION, the same way runtimes/ollama does
// (RT-5.1, member-shared-workspace design.md).
//
// These tests pin that fact rather than invent a toggle to point at:
// sessionConfig is byte-identical whatever the unit's repoContext says (the
// only place a work unit's fields could reach the vendor call, since
// getClient() takes no per-unit argument and is cached for the pod's whole
// life -- see runtime.js), nothing on the request path ever reads
// unit.repoContext, and the one call site that builds the vendor client
// still opens with mode: 'empty' unconditionally. A later change that makes
// this runtime repoContext-aware will touch this file and must update it
// deliberately, not accidentally.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

process.env.CONTROL_URL = 'http://127.0.0.1:1';
process.env.CONVO_ID = 'conv-repocontext';
process.env.COPILOT_GITHUB_TOKEN = 'test-token';
process.env.HOME = tmp('agentops-copilot-repocontext-home-');
process.env.WORKSPACE = tmp('agentops-copilot-repocontext-ws-');

const { sessionConfig } = require('./runtime');
const { translate } = require('./vocabulary');
const { loadMcpServers } = require('./mcp');

const REPO_CONTEXT_VALUES = [undefined, 'load', 'omit'];

function stripCallback(cfg) {
  const { onPermissionRequest, ...rest } = cfg;
  return rest;
}

test("sessionConfig is identical whatever the unit's repoContext says -- there is no load state to toggle off", () => {
  const grant = translate([]);
  const mcp = loadMcpServers('/does/not/exist/mcp.json');
  const configs = REPO_CONTEXT_VALUES.map((repoContext) => {
    const unit = repoContext === undefined ? {} : { repoContext };
    return sessionConfig(unit, grant, mcp, []);
  });
  for (const cfg of configs) {
    assert.strictEqual(cfg.skipCustomInstructions, true);
    assert.strictEqual(cfg.enableConfigDiscovery, false);
  }
  assert.deepStrictEqual(stripCallback(configs[0]), stripCallback(configs[1]));
  assert.deepStrictEqual(stripCallback(configs[1]), stripCallback(configs[2]));
});

test('sessionConfig never reads repoContext off the unit', () => {
  const unit = { repoContext: 'omit', systemPrompt: 'be terse' };
  // A Proxy fails the test the moment anything reads `repoContext` -- a
  // stricter pin than comparing output, since a future branch could read it
  // and still happen to produce today's config for today's call sites.
  const guarded = new Proxy(unit, {
    get(target, prop, receiver) {
      assert.notStrictEqual(prop, 'repoContext', 'sessionConfig read unit.repoContext');
      return Reflect.get(target, prop, receiver);
    },
  });
  const grant = translate([]);
  const mcp = loadMcpServers('/does/not/exist/mcp.json');
  sessionConfig(guarded, grant, mcp, []);
});

test('the vendor client opens with mode: \'empty\' unconditionally, and is built with no per-unit argument', () => {
  // getClient() is deliberately not exported or exercised here (see
  // runtime.js's own comment on it): a test suite that needs the real
  // Copilot SDK to run is a test suite that does not run. Its signature is
  // still a fact about this file, readable without the SDK: zero
  // parameters, called once and cached for the pod's whole life, so no work
  // unit's field -- repoContext included -- can ever reach what it builds.
  const source = fs.readFileSync(path.join(__dirname, 'runtime.js'), 'utf8');
  const match = /async function getClient\(\)\s*{[\s\S]*?\n}/.exec(source);
  assert.ok(match, 'getClient() not found, or no longer takes zero parameters, in runtime.js');
  assert.match(match[0], /mode:\s*'empty'/, "getClient no longer opens mode: 'empty' -- this pin needs updating");
  assert.strictEqual(/\brepoContext\b/.test(match[0]), false, 'getClient now reads repoContext -- this pin needs updating');
});

test("repoContext is not referenced anywhere on this runtime's request path", () => {
  for (const file of ['runtime.js', 'tools.js', 'mcp.js', 'vocabulary.js']) {
    const source = fs.readFileSync(path.join(__dirname, file), 'utf8');
    assert.strictEqual(/\brepoContext\b/.test(source), false, `${file} now references repoContext -- this pin needs updating`);
  }
});
