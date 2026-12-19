// Unit tests for strata.js — the optional pi-strata wiring. Pure functions:
// the enable gate, strata.json seeding from env, the models.json override
// fragment, and the loader options. The live extension load + resolution +
// session-wired run are proven in runtime.live.test.js against the real SDK
// and a loopback fake speaking Strata's discovery shape.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const { strataEnabled, strataDir, seedStrata, providerConfig, loaderOptions } = require('./strata');

function tmp() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'agentops-strata-'));
}

test('strataEnabled is off unless the env explicitly says on', () => {
  for (const v of ['', 'false', '0', 'no', 'off', 'anything']) {
    assert.strictEqual(strataEnabled({ PI_STRATA_ENABLED: v }), false, `${v} must be off`);
  }
  assert.strictEqual(strataEnabled({}), false, 'unset is off — Strata is opt-in');
  for (const v of ['true', '1', 'yes', 'on', 'TRUE', ' On ']) {
    assert.strictEqual(strataEnabled({ PI_STRATA_ENABLED: v }), true, `${v} must be on`);
  }
});

test('strataDir resolves the installed package directory', () => {
  const dir = strataDir();
  const manifest = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'));
  assert.ok(manifest.pi && manifest.pi.extensions.length, 'the SDK expands its pi manifest');
});

test('seedStrata writes strata.json from the chart env, never reading env in the extension', () => {
  const dir = tmp();
  const env = {
    PI_STRATA_BASE_URL: 'http://strata.example.com:8080/v1',
    PI_MAX_TOKENS: '16384',
    PI_STRATA_SESSION: 'false',
    PI_STRATA_PRIORITY: '-3',
    PI_STRATA_PREFIX: 'system',
    PI_STRATA_REASONING: '{"off":"none","high":"high"}',
  };
  seedStrata({ agentDir: dir, provider: 'strata', apiKey: 'sk-strata', env });
  const cfg = JSON.parse(fs.readFileSync(path.join(dir, 'strata.json'), 'utf8'));
  assert.strictEqual(cfg.provider, 'strata');
  assert.strictEqual(cfg.baseUrl, 'http://strata.example.com:8080/v1');
  assert.strictEqual(cfg.apiKey, 'sk-strata');
  assert.strictEqual(cfg.maxTokens, 16384);
  assert.strictEqual(cfg.session, false);
  assert.strictEqual(cfg.priority, -3);
  assert.strictEqual(cfg.prefix, 'system');
  assert.deepStrictEqual(cfg.reasoning, { off: 'none', high: 'high' });
  assert.strictEqual(env.PI_CODING_AGENT_DIR, dir, 'the extension reads its config from the runtime agent dir');
});

test('seedStrata keeps extension defaults for absent knobs and survives a malformed reasoning map', () => {
  const dir = tmp();
  const env = { PI_STRATA_BASE_URL: 'http://strata.example.com/v1', PI_STRATA_REASONING: 'not-json' };
  seedStrata({ agentDir: dir, provider: 'strata', apiKey: 'k', env });
  const cfg = JSON.parse(fs.readFileSync(path.join(dir, 'strata.json'), 'utf8'));
  assert.strictEqual(cfg.baseUrl, 'http://strata.example.com/v1');
  assert.ok(!('reasoning' in cfg), 'a malformed map is ignored, the extension defaults stand');
  assert.ok(!('priority' in cfg) && !('prefix' in cfg), 'absent knobs are not written');
});

test('seedStrata merges into an existing strata.json without dropping other keys', () => {
  const dir = tmp();
  fs.writeFileSync(path.join(dir, 'strata.json'), JSON.stringify({ timeoutMs: 9000 }));
  seedStrata({ agentDir: dir, provider: 'strata', apiKey: 'k', env: { PI_STRATA_BASE_URL: 'http://s.example.com/v1' } });
  const cfg = JSON.parse(fs.readFileSync(path.join(dir, 'strata.json'), 'utf8'));
  assert.strictEqual(cfg.timeoutMs, 9000, 'an existing key is preserved');
  assert.strictEqual(cfg.baseUrl, 'http://s.example.com/v1');
});

test('providerConfig states only the override layer, never a models entry', () => {
  assert.deepStrictEqual(providerConfig('m', 65536, 16384), { modelOverrides: { m: { contextWindow: 65536, maxTokens: 16384 } } });
  assert.deepStrictEqual(providerConfig('m', 65536, 0), { modelOverrides: { m: { contextWindow: 65536 } } });
  assert.deepStrictEqual(providerConfig('m', 0, 0), {}, 'no limit means no provider config at all');
});

test('loaderOptions adds the extension path only when enabled', () => {
  assert.deepStrictEqual(loaderOptions({}, { agentDir: tmp(), env: {} }), {}, 'off adds nothing');
  const on = loaderOptions({}, { agentDir: tmp(), env: { PI_STRATA_ENABLED: 'true' } });
  assert.deepStrictEqual(on.additionalExtensionPaths, [strataDir()], 'on loads the package into the session');
});
