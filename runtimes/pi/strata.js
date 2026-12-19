'use strict';

// strata.js — the OPTIONAL `pi-strata` package (npm:pi-strata), which adds
// Strata as a pi provider: models discovered from the server, Strata's
// reasoning levels, sessions (strata_session), one-shot summaries and side
// calls (strata_checkpoint), pinned shared prefixes (strata_prefix) and turn
// priority (strata_priority).
//
// OFF by default; the chart's `pi.strata.enabled` switches it on through the
// `PI_STRATA_ENABLED` env this file reads. It follows alibaba.js's posture,
// with two Strata-specific facts:
//
//   - THE EXTENSION READS strata.json, NEVER THE ENVIRONMENT. Its config.ts
//     states "No setting is read from the environment". So this file seeds
//     strata.json in the agent directory from the chart's PI_STRATA_* env
//     before the extension factory runs, exactly as alibaba.js seeds the
//     credential the Alibaba extension reads.
//   - THE PROVIDER IS REGISTERED AS AN OBJECT, with custom stream functions
//     that add Strata's request fields from session events (session_start,
//     before_provider_request). So the extension is loaded BOTH into the
//     standalone ModelRuntime getModelContext resolves against (registration
//     here) AND into the session resource loader (loaderOptions), where the
//     SDK's ExtensionRunner re-registers it session-wired into that same
//     runtime. The standalone registration is what makes getModel resolve;
//     the loader registration is what makes a run carry strata_session.
//
// NO TOOL IS ADDED TO A SESSION. The extension registers a provider, flags and
// a `/strata` command, never a tool; openSession's explicit `tools:` list and
// the deny-by-default tool_call hook are unchanged.

const fs = require('fs');
const path = require('path');

// A value counts as "on" only when it says so. Unset, empty or anything else is
// off — Strata is an opt-in provider, like Alibaba, not the bundle's baseline.
function strataEnabled(env = process.env) {
  const v = String(env.PI_STRATA_ENABLED ?? '').trim().toLowerCase();
  return ['true', '1', 'yes', 'on'].includes(v);
}

// The installed package's directory, which the SDK's extension loader expands
// through the package's own `pi` manifest (`pi.extensions`).
function strataDir() {
  return path.dirname(require.resolve('pi-strata/package.json'));
}

function positiveInt(v) {
  const n = Number.parseInt(v || '', 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

function readJSON(p, fallback) {
  try { return JSON.parse(fs.readFileSync(p, 'utf8')); } catch { return fallback; }
}

// seedStrata writes strata.json from the chart's env before the extension's
// loadConfig reads it. baseUrl and the credential are required (the chart fails
// the render without them); the feature knobs are optional and fall back to the
// extension's own defaults when absent. The provider id is PI_PROVIDER (strata).
function seedStrata({ agentDir, provider, apiKey, env = process.env }) {
  // The extension reads its config from PI_CODING_AGENT_DIR || ~/.pi/agent.
  // Pin it to the runtime's own agent directory so the two are one string.
  env.PI_CODING_AGENT_DIR = agentDir;
  const config = readJSON(path.join(agentDir, 'strata.json'), {});
  config.provider = provider || 'strata';
  const baseUrl = String(env.PI_STRATA_BASE_URL || '').trim();
  if (baseUrl) config.baseUrl = baseUrl;
  if (apiKey) config.apiKey = apiKey;
  const maxTokens = positiveInt(env.PI_MAX_TOKENS);
  if (maxTokens) config.maxTokens = maxTokens;
  if (env.PI_STRATA_REASONING) {
    try { config.reasoning = JSON.parse(env.PI_STRATA_REASONING); } catch { /* keep defaults on a malformed map */ }
  }
  if (env.PI_STRATA_SESSION !== undefined && env.PI_STRATA_SESSION !== '') {
    config.session = ['true', '1', 'yes', 'on'].includes(String(env.PI_STRATA_SESSION).trim().toLowerCase());
  }
  if (env.PI_STRATA_PRIORITY !== undefined && env.PI_STRATA_PRIORITY !== '') {
    const n = Number.parseInt(env.PI_STRATA_PRIORITY, 10);
    if (Number.isSafeInteger(n)) config.priority = n;
  }
  if (env.PI_STRATA_PREFIX === 'off' || env.PI_STRATA_PREFIX === 'system') config.prefix = env.PI_STRATA_PREFIX;
  fs.mkdirSync(agentDir, { recursive: true });
  fs.writeFileSync(path.join(agentDir, 'strata.json'), JSON.stringify(config, null, 2), { mode: 0o600 });
}

// registerStrataProviders loads the extension through the SDK's jiti loader and
// drains its provider registration into the standalone ModelRuntime. Strata
// registers a provider OBJECT (native), so the native pending list is the one
// that carries it; the name/config list is drained too for completeness. The
// factory primes the model catalog from the server before registering, so the
// catalog is present by the time this returns. Errors fail the run, never leave
// getModel silently undefined.
async function registerStrataProviders(sdk, modelRuntime, { cwd, agentDir }) {
  const loaded = await sdk.discoverAndLoadExtensions([strataDir()], cwd, agentDir);
  if (loaded.errors && loaded.errors.length) {
    throw new Error(`pi-strata failed to load: ${loaded.errors.map((e) => `${e.path}: ${e.error}`).join('; ')}`);
  }
  for (const { name, config } of loaded.runtime.pendingProviderRegistrations) {
    modelRuntime.registerProvider(name, config);
  }
  for (const r of loaded.runtime.pendingNativeProviderRegistrations) {
    modelRuntime.registerNativeProvider(r.provider ?? r);
  }
}

// loaderOptions is what buildResourceLoader spreads into DefaultResourceLoader:
// the extension path when Strata is on, so the session's ExtensionRunner
// re-registers the provider session-wired (the stream functions then read the
// live session id and main-turn mark). Empty when off.
function loaderOptions(sdk, { agentDir, env = process.env }) {
  if (!strataEnabled(env)) return {};
  env.PI_CODING_AGENT_DIR = agentDir;
  return { additionalExtensionPaths: [strataDir()] };
}

// providerConfig is the models.json fragment: ONLY the limit overrides, never a
// `models` entry (the extension owns the discovered catalog). Empty when no limit
// is declared, so the provider is omitted entirely — an empty provider config
// would make the SDK's composer throw.
function providerConfig(model, contextWindow, maxTokens) {
  const overrides = {};
  if (contextWindow) overrides.contextWindow = contextWindow;
  if (maxTokens) overrides.maxTokens = maxTokens;
  if (!Object.keys(overrides).length) return {};
  return { modelOverrides: { [model]: overrides } };
}

module.exports = {
  strataEnabled, strataDir, seedStrata, registerStrataProviders, loaderOptions, providerConfig,
};
