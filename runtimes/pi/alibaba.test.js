// Unit tests for alibaba.js — the optional pi-alibaba-models wiring. Pure
// functions only: the enable gate, endpoint resolution, the models.json
// override fragment, and the credential/config seeding. The live extension
// load + resolution + run are proven in runtime.live.test.js against the real
// SDK and a loopback fake.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const {
  alibabaEnabled, alibabaDir, resolveEndpoints, providerConfig, seedAlibaba,
} = require('./alibaba');

function tmp() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'agentops-alibaba-'));
}

test('alibabaEnabled is off unless the env explicitly says on', () => {
  for (const v of ['', 'false', '0', 'no', 'off', 'anything']) {
    assert.strictEqual(alibabaEnabled({ PI_ALIBABA_ENABLED: v }), false, `${v} must be off`);
  }
  assert.strictEqual(alibabaEnabled({}), false, 'unset is off — Alibaba is opt-in');
  for (const v of ['true', '1', 'yes', 'on', 'TRUE', ' On ']) {
    assert.strictEqual(alibabaEnabled({ PI_ALIBABA_ENABLED: v }), true, `${v} must be on`);
  }
});

test('alibabaDir resolves the installed package directory', () => {
  const dir = alibabaDir();
  assert.ok(fs.existsSync(path.join(dir, 'package.json')), 'the package is a dependency');
  const manifest = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'));
  assert.ok(manifest.pi && manifest.pi.extensions.length, 'the SDK expands its pi manifest');
});

test('resolveEndpoints picks region defaults and lets an explicit URL override either half', () => {
  const intl = resolveEndpoints({});
  assert.match(intl.planOpenAI, /token-plan\.ap-southeast-1/);
  assert.match(intl.planAnthropic, /apps\/anthropic$/);
  assert.strictEqual(intl.cloudDomain, 'dashscope-intl.aliyuncs.com');
  assert.strictEqual(intl.cloudApiFormat, 'anthropic-messages');

  const cn = resolveEndpoints({ PI_ALIBABA_REGION: 'china' });
  assert.match(cn.planOpenAI, /token-plan\.cn-beijing/);
  assert.strictEqual(cn.cloudDomain, 'dashscope.aliyuncs.com');

  const custom = resolveEndpoints({
    PI_ALIBABA_REGION: 'china',
    PI_ALIBABA_PLAN_OPENAI: 'http://proxy/v1',
    PI_ALIBABA_CLOUD_DOMAIN: 'dashscope.example.com',
    PI_ALIBABA_CLOUD_API_FORMAT: 'openai-completions',
  });
  assert.strictEqual(custom.planOpenAI, 'http://proxy/v1', 'an explicit URL wins over the region default');
  assert.match(custom.planAnthropic, /cn-beijing/, 'the unset half keeps the region default');
  assert.strictEqual(custom.cloudDomain, 'dashscope.example.com');
  assert.strictEqual(custom.cloudApiFormat, 'openai-completions');
});

test('providerConfig states only the override layer, never a models entry', () => {
  assert.deepStrictEqual(providerConfig('qwen3.7-max', 400000, 65536), {
    modelOverrides: { 'qwen3.7-max': { contextWindow: 400000, maxTokens: 65536 } },
  });
  assert.deepStrictEqual(providerConfig('qwen3.7-max', 400000, 0), {
    modelOverrides: { 'qwen3.7-max': { contextWindow: 400000 } },
  });
  assert.deepStrictEqual(providerConfig('qwen3.7-max', 0, 0), {}, 'no limit means no provider config at all');
});

test('seedAlibaba writes the Plan credential and endpoints the extension reads', () => {
  const dir = tmp();
  seedAlibaba({ agentDir: dir, provider: 'alibaba-plan', apiKey: 'sk-sp-key', env: {} });
  const auth = JSON.parse(fs.readFileSync(path.join(dir, 'auth.json'), 'utf8'));
  assert.strictEqual(auth['alibaba-plan'].type, 'oauth');
  assert.strictEqual(auth['alibaba-plan'].access, 'sk-sp-key');
  const refresh = JSON.parse(auth['alibaba-plan'].refresh);
  assert.match(refresh.openai, /token-plan/);
  assert.ok(auth['alibaba-plan'].expires > Date.now(), 'the credential is long-lived, no interactive refresh');
  const cfg = JSON.parse(fs.readFileSync(path.join(dir, 'alibaba-config.json'), 'utf8'));
  assert.strictEqual(cfg.planOpenAI, refresh.openai, 'config and credential agree on the endpoint');
});

test('seedAlibaba projects the Cloud credential to DASHSCOPE_API_KEY, never auth.json', () => {
  const dir = tmp();
  const env = {};
  seedAlibaba({ agentDir: dir, provider: 'alibaba-cloud', apiKey: 'sk-cloud', env });
  assert.strictEqual(env.DASHSCOPE_API_KEY, 'sk-cloud', 'the extension references $DASHSCOPE_API_KEY');
  assert.ok(!fs.existsSync(path.join(dir, 'auth.json')), 'Cloud needs no oauth-shaped auth entry');
});

test('seedAlibaba merges into an existing auth.json without touching other providers', () => {
  const dir = tmp();
  fs.writeFileSync(path.join(dir, 'auth.json'), JSON.stringify({ anthropic: { type: 'api_key', key: 'sk-ant' } }));
  seedAlibaba({ agentDir: dir, provider: 'alibaba-plan', apiKey: 'sk-sp-key', env: {} });
  const auth = JSON.parse(fs.readFileSync(path.join(dir, 'auth.json'), 'utf8'));
  assert.strictEqual(auth.anthropic.key, 'sk-ant', 'another provider credential is preserved');
  assert.strictEqual(auth['alibaba-plan'].access, 'sk-sp-key');
});

test('seedAlibaba with no key seeds the config but no credential', () => {
  const dir = tmp();
  const env = {};
  seedAlibaba({ agentDir: dir, provider: 'alibaba-plan', apiKey: '', env });
  assert.ok(fs.existsSync(path.join(dir, 'alibaba-config.json')), 'endpoints are still written');
  assert.ok(!fs.existsSync(path.join(dir, 'auth.json')), 'no key means no credential — the runtime fails at START on PI_API_KEY');
  assert.strictEqual(env.DASHSCOPE_API_KEY, undefined);
});
