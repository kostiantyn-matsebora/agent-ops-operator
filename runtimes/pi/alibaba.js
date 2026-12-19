'use strict';

// alibaba.js — the OPTIONAL `pi-alibaba-models` package (npm:pi-alibaba-models),
// the same pi extension that adds Alibaba Model Studio to a pi session: the
// Coding Plan subscription provider (`alibaba-plan`) and the pay-per-token
// Cloud provider (`alibaba-cloud`), International + China endpoints, Anthropic
// and OpenAI shapes, native thinking levels, and a live model catalog.
//
// OFF by default; the chart's `pi.alibabaCloud.enabled` switches it on through
// the `PI_ALIBABA_ENABLED` env this file reads. Three facts bound what it does
// here, mirroring picode.js's own posture:
//
//   - THE EXTENSION OWNS THE PROVIDER CATALOG AND AUTH. It registers
//     `alibaba-plan`/`alibaba-cloud` with full model definitions (reasoning,
//     compat.thinkingFormat, thinkingLevelMap, contextWindow, maxTokens) fetched
//     from the endpoint's own /models list. This runtime never writes a bare
//     `models` entry that would replace that catalog — it registers the
//     extension's providers into the SAME standalone ModelRuntime
//     `getModelContext` resolves against, and states chart-set limits through
//     `modelOverrides`, the topmost layer that preserves the catalog (verified
//     live against the pinned SDK's composeModelProvider).
//   - NO TOOL IS ADDED TO A SESSION. The extension registers providers and a
//     `/alibaba` command, never a tool; `openSession`'s explicit `tools:` list
//     and the deny-by-default `tool_call` hook are unchanged.
//   - IT IS HEADLESS. The Plan provider's interactive OAuth login is never
//     used: this file seeds the credential the extension reads (auth.json for
//     Plan, $DASHSCOPE_API_KEY for Cloud) from the chart's credential Secret
//     before the extension factory runs, so a pod resolves a model with no
//     prompt. The extension's own `session_start` refresh is not relied on —
//     the catalog fetched at registration stands for the pod's life.

const fs = require('fs');
const os = require('os');
const path = require('path');

// A value counts as "on" only when it says so. Unset, empty or anything else
// is off, so a runtime started without the chart's env never loads the
// extension — the opposite default from picode, because Alibaba is an opt-in
// provider, not the bundle's baseline behaviour.
function alibabaEnabled(env = process.env) {
  const v = String(env.PI_ALIBABA_ENABLED ?? '').trim().toLowerCase();
  return ['true', '1', 'yes', 'on'].includes(v);
}

// The installed package's directory, which the SDK's extension loader expands
// through the package's own `pi` manifest (`pi.extensions`).
function alibabaDir() {
  return path.dirname(require.resolve('pi-alibaba-models/package.json'));
}

// The extension reads its config and credentials from os.homedir()/.pi/agent
// (hardcoded in the package). The runtime's PI_AGENT_DIR defaults to exactly
// that, so the two are one directory; a caller that moves PI_AGENT_DIR must
// move HOME with it or the extension would read a different store.
function extensionAgentDir() {
  return path.join(os.homedir(), '.pi', 'agent');
}

const PLAN_ENDPOINTS = {
  international: {
    openai: 'https://token-plan.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1',
    anthropic: 'https://token-plan.ap-southeast-1.maas.aliyuncs.com/apps/anthropic',
  },
  china: {
    openai: 'https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1',
    anthropic: 'https://token-plan.cn-beijing.maas.aliyuncs.com/apps/anthropic',
  },
};
const CLOUD_DOMAINS = { international: 'dashscope-intl.aliyuncs.com', china: 'dashscope.aliyuncs.com' };

// resolveEndpoints picks the region defaults, then lets an explicit endpoint
// env override either half. The chart states `region` (international|china);
// a self-hosted or proxied endpoint sets the URL env directly.
function resolveEndpoints(env = process.env) {
  const region = String(env.PI_ALIBABA_REGION || 'international').trim().toLowerCase() === 'china' ? 'china' : 'international';
  const plan = PLAN_ENDPOINTS[region];
  return {
    planOpenAI: String(env.PI_ALIBABA_PLAN_OPENAI || '').trim() || plan.openai,
    planAnthropic: String(env.PI_ALIBABA_PLAN_ANTHROPIC || '').trim() || plan.anthropic,
    cloudDomain: String(env.PI_ALIBABA_CLOUD_DOMAIN || '').trim() || CLOUD_DOMAINS[region],
    cloudApiFormat: String(env.PI_ALIBABA_CLOUD_API_FORMAT || '').trim() === 'openai-completions' ? 'openai-completions' : 'anthropic-messages',
  };
}

function readJSON(p, fallback) {
  try { return JSON.parse(fs.readFileSync(p, 'utf8')); } catch { return fallback; }
}
function writeJSON(p, data) {
  fs.mkdirSync(path.dirname(p), { recursive: true });
  fs.writeFileSync(p, JSON.stringify(data, null, 2), { mode: 0o600 });
}

// seedAlibaba writes the credential and endpoint config the extension reads,
// BEFORE its factory runs. Plan stores an oauth-shaped credential (the shape
// the extension's own login produces) whose `refresh` blob carries the
// endpoints, so resolvePlanEndpoints picks them up without a second source.
// Cloud authenticates from $DASHSCOPE_API_KEY, which the extension references
// as its apiKey. A missing key seeds nothing — the runtime fails at START on
// PI_API_KEY already, so this never silently authenticates as another provider.
function seedAlibaba({ agentDir, provider, apiKey, env = process.env }) {
  const ep = resolveEndpoints(env);
  const config = readJSON(path.join(agentDir, 'alibaba-config.json'), {});
  config.planOpenAI = ep.planOpenAI;
  config.planAnthropic = ep.planAnthropic;
  config.cloudDomain = ep.cloudDomain;
  config.cloudApiFormat = ep.cloudApiFormat;
  writeJSON(path.join(agentDir, 'alibaba-config.json'), config);

  if (!apiKey) return;
  if (provider === 'alibaba-cloud') {
    env.DASHSCOPE_API_KEY = apiKey;
    return;
  }
  // Plan (the default): merge into auth.json without touching other providers.
  const authPath = path.join(agentDir, 'auth.json');
  const auth = readJSON(authPath, {});
  auth['alibaba-plan'] = {
    type: 'oauth',
    access: apiKey,
    refresh: JSON.stringify({ openai: ep.planOpenAI, anthropic: ep.planAnthropic }),
    expires: Date.now() + 365 * 86400000,
  };
  writeJSON(authPath, auth);
}

// registerAlibabaProviders loads the extension through the SDK's own jiti-based
// loader (the package ships TypeScript, which Node refuses to strip under
// node_modules) and drains its provider registrations into the standalone
// ModelRuntime `getModelContext` resolves against. The extension's factory is
// async and fetches its live catalog before registering, so the catalog is
// present by the time this returns. Errors are surfaced, never swallowed: a
// provider that failed to load must fail the run, not leave getModel undefined.
async function registerAlibabaProviders(sdk, modelRuntime, { cwd, agentDir }) {
  const loaded = await sdk.discoverAndLoadExtensions([alibabaDir()], cwd, agentDir);
  if (loaded.errors && loaded.errors.length) {
    throw new Error(`pi-alibaba-models failed to load: ${loaded.errors.map((e) => `${e.path}: ${e.error}`).join('; ')}`);
  }
  for (const { name, config } of loaded.runtime.pendingProviderRegistrations) {
    modelRuntime.registerProvider(name, config);
  }
  return loaded.runtime.pendingProviderRegistrations.map((r) => r.name);
}

// providerConfig is the models.json fragment for the selected provider: ONLY
// the limit overrides, never a `models` entry (the extension owns the catalog).
// Empty when no limit is declared, so the provider is omitted from models.json
// entirely — an empty provider config would make the SDK's composer throw.
function providerConfig(model, contextWindow, maxTokens) {
  const overrides = {};
  if (contextWindow) overrides.contextWindow = contextWindow;
  if (maxTokens) overrides.maxTokens = maxTokens;
  if (!Object.keys(overrides).length) return {};
  return { modelOverrides: { [model]: overrides } };
}

module.exports = {
  alibabaEnabled, alibabaDir, extensionAgentDir, resolveEndpoints,
  seedAlibaba, registerAlibabaProviders, providerConfig,
};
