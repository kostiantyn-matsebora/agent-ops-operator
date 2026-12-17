// agentops pi agent runtime — a HARNESS behind the shared runtime-host
// library (runtimes/host/node), which serves the run API on RUN_API_ADDR:
//   1. the host calls ready(), then execute(unit, { signal }) once per unit
//   2. execute() runs the pi coding agent (through its SDK, in-process)
//      against the already-populated workspace at WORKSPACE, streaming a
//      formatted transcript to STDOUT, and returns the completion report
//   3. the host trims the report to the published bounds and serves it
//
// This process never polls the manager, never heartbeats, times nothing out
// and decides no idle exit: the input-consumer container claims the work,
// renews it, bounds a run, reports it and shuts this process down. A cancel
// arrives as the signal's abort and stops the session.
//
// multi-repo-workspace moved cloning into the `workspace-sync` init
// container, ahead of this process ever starting — this runtime holds no
// git credential and runs no clone/fetch of its own. It reads WORKSPACE
// (always set) and START_DIR (set only when the conversation's
// `workingDir` resolves), and a work unit's `agentFile` (an absolute path,
// exclusive with `agent`) names the definition to read instead of
// resolving `agent` under WORKSPACE itself.
//
// THE FOURTH RUNTIME, and the second (after copilot) whose vendor owns its
// own tool vocabulary and its own session store. Both are translated HERE —
// vocabulary.js, tools.js — and neither reaches a CRD. A Pipeline binds the
// same toolsets it binds for every other runtime.
//
// THE CONTEXT HANDLE IS MINTED HERE, never pi's own. Confirmed live
// (design.md's spike S3): `SessionManager.create(cwd, sessionDir, {id})`
// mints a session whose own id IS the id this process generated, and
// `SessionManager.findById`/`.open` resolve it back — no id-to-session
// mapping file needed, unlike D5's original assumption. Each context gets
// its OWN sessionDir under SESSIONS_ROOT, which is $HOME/.pi/agent/sessions
// by default — the CONTEXT volume, or the pod-local copy context-sync
// restores. The bundle declares that path; this file assumes nothing else
// about it.
//
// INTEGRATION POINTS FOR LATER SECTIONS OF THIS CHANGE, left deliberately
// visible rather than stubbed out:
//   - section 3 (mcp.js): wired. buildResourceLoader's extensionFactories
//     array carries mcp.js's registerMcpTools beside the tool_call-permission
//     factory this file already registers — grant.mcpPatterns (from
//     vocabulary.translate) is what it resolves against.
//   - section 4 (report.js): wired. `attempt()`'s `state.calls` is a
//     `newCallRecorder()`, fed by `onEvent` beside the transcript
//     bookkeeping it already does, and its `report()` is spread into
//     `attempt()`'s return value alongside `result`/`brief`.

'use strict';

const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const { readAgentDefinition, agentFileDefinition, composeAllowedTools, safeJoin, sanitizeLog } = require('./tools');
const { translate, decide, checkInventory } = require('./vocabulary');
const { confirmContextMissing } = require('./continuity');
const { registerMcpTools } = require('./mcp');
const { newCallRecorder } = require('./report');
const { loaderOptions: piCodeLoaderOptions, piCodeEnabled } = require('./picode');

const WORKSPACE = process.env.WORKSPACE || '/workspace';
// START_DIR is only ever set by the manager when the conversation's
// `workingDir` resolves — absent means start in WORKSPACE itself.
const START_DIR = process.env.START_DIR || '';
// MCP_CONFIG is read by mcp.js's loadMcpServers, through buildResourceLoader's
// registerMcpTools call below — declared here, beside every other env fact
// this runtime reads, rather than left for mcp.js alone to default silently.
const MCP_CONFIG = process.env.MCP_CONFIG || '/etc/agentops/mcp.json';
const HOME = process.env.HOME || '/data/context';
// PI_AGENT_DIR is the SDK's own `agentDir`: auth.json, models.json and the
// models-store cache live there (spike S4). Set explicitly so the path the
// bundle declares to context-sync and the path the runtime writes are one
// string, decided in one place — same reasoning as copilot's COPILOT_HOME.
const PI_AGENT_DIR = process.env.PI_AGENT_DIR || path.join(HOME, '.pi', 'agent');
// SESSIONS_ROOT holds one subdirectory per minted runtimeContextId (S3/S4),
// bypassing pi's own cwd-based path encoding entirely.
const SESSIONS_ROOT = path.join(PI_AGENT_DIR, 'sessions');
// Provider/model/credential are env (D7) — THIS runtime's own naming, since
// neither the chart bundle (section 6) nor the specification (section 7) had
// run yet when this was written. Flagged in the hand-back report as a
// cross-lane interface a later dispatch must agree with, not invent a second
// time.
const PI_PROVIDER = process.env.PI_PROVIDER || 'default';
const PI_PROVIDER_API = process.env.PI_PROVIDER_API || '';
const PI_BASE_URL = process.env.PI_BASE_URL || '';
const PI_MODEL = process.env.PI_MODEL || '';
const PI_API_KEY = process.env.PI_API_KEY || '';
// The model's limits, from the chart's `contextWindow`/`maxOutputTokens`.
// Unset (or not a positive integer) leaves the model entry bare, so pi keeps
// its own defaults — 128000 window, 16384 output tokens — as before.
function positiveInt(v) {
  const n = Number.parseInt(v || '', 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}
const PI_CONTEXT_WINDOW = positiveInt(process.env.PI_CONTEXT_WINDOW);
const PI_MAX_TOKENS = positiveInt(process.env.PI_MAX_TOKENS);

// modelEntry is the model's `models.json` entry: the id, plus the limits when
// declared. Without them pi clamps `max_tokens` to 1 once a request outgrows
// the window it assumed, and the provider answers with one token and `length`.
function modelEntry(id, contextWindow, maxTokens) {
  return {
    id,
    ...(contextWindow ? { contextWindow } : {}),
    ...(maxTokens ? { maxTokens } : {}),
  };
}

// lengthStopMessage names a run whose turn ended on the token limit with no
// text, with the counts, instead of a bare "no answer".
function lengthStopMessage(info) {
  const u = info.usage || {};
  const inTok = (u.input || 0) + (u.cacheRead || 0) + (u.cacheWrite || 0);
  return `The model stopped at its token limit before answering (stop reason length; ${inTok} input tokens, ${u.output || 0} output tokens) — set the runtime's contextWindow and maxOutputTokens to the model's real limits, or shorten what the agent reads.`;
}
// Guarded on require.main so this file can be `require()`d by its own test
// suite -- coverage's only way to reach the functions below -- without also
// exiting the test process, installing real signal handlers on it, or
// starting the network loop at the bottom.
if (require.main === module) {
if (!PI_API_KEY) {
  // Fail at START, not on the first run: a missing credential is a wiring
  // fact, and a pod that is ready for work it can never do looks healthy.
  console.error('[runtime] PI_API_KEY is required (the bundle projects it from its credential Secret)');
  process.exit(1);
}
if (!PI_MODEL) {
  console.error('[runtime] PI_MODEL is required (no model, nothing to resolve a session against)');
  process.exit(1);
}
}

// startDirectory is where the agent starts (D7): START_DIR when the
// conversation's `workingDir` resolved one, WORKSPACE otherwise.
function startDirectory() {
  return START_DIR || WORKSPACE;
}

// ---- the SDK client ----------------------------------------------------------

let sdk = null;
let cachedModelCtx = null;

// Loaded lazily so the unit tests can require the modules beside this file
// without the SDK ever importing — pi is ESM-only (no `require()` entry at
// all, confirmed live), and a test suite that pays its import cost on every
// `require('./runtime')` is a test suite that runs slower for no reason most
// of its own tests need.
async function getSdk() {
  if (!sdk) sdk = await import('@earendil-works/pi-coding-agent');
  return sdk;
}

// getModelContext resolves the provider/model/credential env into a live
// `ModelRuntime` and the `Model` object every session is created against.
// File-based (`ModelRuntime.create({modelsPath, authPath})`), never
// `registerProvider()` — the latter's model schema requires `name`/`input`/
// `cost` even for a minimal entry (confirmed live, crashes otherwise), while
// the file schema tolerates a bare `{id}`, which is all this runtime ever has
// to offer for a BYOK/self-hosted endpoint.
async function getModelContext() {
  if (cachedModelCtx) return cachedModelCtx;
  const s = await getSdk();
  fs.mkdirSync(PI_AGENT_DIR, { recursive: true });
  const modelsPath = path.join(PI_AGENT_DIR, 'models.json');
  const authPath = path.join(PI_AGENT_DIR, 'auth.json');
  const providerConfig = {
    apiKey: PI_API_KEY,
    ...(PI_PROVIDER_API ? { api: PI_PROVIDER_API } : {}),
    ...(PI_BASE_URL ? { baseUrl: PI_BASE_URL } : {}),
    models: [modelEntry(PI_MODEL, PI_CONTEXT_WINDOW, PI_MAX_TOKENS)],
  };
  fs.writeFileSync(modelsPath, JSON.stringify({ providers: { [PI_PROVIDER]: providerConfig } }));
  const modelRuntime = await s.ModelRuntime.create({ modelsPath, authPath, allowModelNetwork: false });
  const model = modelRuntime.getModel(PI_PROVIDER, PI_MODEL);
  if (!model) throw new Error(`model "${PI_MODEL}" not found under provider "${PI_PROVIDER}" — check PI_PROVIDER/PI_MODEL`);
  cachedModelCtx = { modelRuntime, model };
  return cachedModelCtx;
}

// logInventoryGaps cross-checks the built-in names this run granted against
// what the live session actually registered (design's "Risks" row: a vendor
// name that moves must surface on every run, not just the first).
function logInventoryGaps(session, builtinNames) {
  try {
    const gaps = checkInventory(builtinNames, session.getActiveToolNames());
    for (const gap of gaps) console.log(`[runtime] WARNING: ${gap}`);
  } catch (e) {
    console.log(`[runtime] built-in inventory check skipped: ${e.message}`);
  }
}

// ---- transcript ---------------------------------------------------------------

// extractBrief pulls a standalone `<brief>...</brief>` block (format.md) out
// of the agent's final text, mirroring the block grammar's own recognition
// rule — the tag alone on its own line — closely enough for this one tag.
// `brief` is a CONTRACT FIELD, never a displayed section, so it is removed
// from what becomes `result` (same rule, same shape, as every other
// runtime). Inlined rather than required from a report.js this change does
// not create in this section — claude's runtime.js keeps the same function
// inline rather than in its own report.js, the precedent this follows.
function extractBrief(text) {
  const m = /^<brief>[ \t]*\r?\n([\s\S]*?)\r?\n^<\/brief>[ \t]*(?:\r?\n)*/m.exec(text);
  if (!m) return { text, brief: '' };
  // The runtime-host library bounds it (512 bytes) with every other field.
  const brief = m[1].trim().replace(/\s+/g, ' ');
  return { text: (text.slice(0, m.index) + text.slice(m.index + m[0].length)).trim(), brief };
}

// onEvent folds pi's AgentSession events into one run's transcript/state.
// Kept to a `switch` over confirmed event `type`s (spike S5) rather than a
// generic dump, so an event shape this runtime does not expect is ignored
// instead of corrupting the transcript.
// enforceTurnLimit stops a run that has used its `turnLimit` and still wants
// to go on. The limit is the manager's hard ceiling (a coordinator's
// `limits.maxMemberTurns`), not the profile's `maxTurns`, which this runtime
// has never enforced. A turn that ended with an answer (stopReason other than
// `toolUse`) is a run that finished on its own at the limit, so it is left
// alone and reported as the success it is.
function enforceTurnLimit(state, msg) {
  if (!(state.turnLimit > 0) || state.limitHit) return;
  if (state.turns < state.turnLimit || msg.stopReason !== 'toolUse') return;
  state.limitHit = true;
  console.log(`[runtime] turn limit ${state.turnLimit} reached — stopping the run`);
  if (typeof state.abort === 'function') {
    // abort() settles the pending prompt(). A rejection here would only be
    // the abort itself, never a reason to take the run down.
    Promise.resolve().then(() => state.abort()).catch(() => {});
  }
}

// turnLimitResult is what a run stopped at its turn limit reports: failed,
// saying why, and carrying whatever the agent had said so far so the caller
// still has its partial findings.
function turnLimitResult(state) {
  const said = state.lastText ? `\n\nWhat it had so far:\n${state.lastText}` : '';
  return `Stopped at the limit of ${state.turnLimit} turns for one task. The work is incomplete.${said}`;
}

function onEvent(ev, state) {
  try {
    // section 4 (report.js): a recorder shaped like runtimes/copilot's own
    // `newCallRecorder` plugs into this same event stream, beside (never
    // instead of) the transcript bookkeeping below — guarded on `state.calls`
    // so the existing onEvent unit tests, which construct a bare transcript
    // state with no recorder, are untouched.
    if (state.calls) state.calls.note(ev);
    switch (ev.type) {
      case 'turn_end': {
        state.turns++;
        const msg = ev.message || {};
        enforceTurnLimit(state, msg);
        if (msg.stopReason === 'error') {
          state.errors.push(String(msg.errorMessage || 'turn error'));
          process.stdout.write(`[error] ${state.errors[state.errors.length - 1]}\n`);
          return;
        }
        const text = (msg.content || [])
          .filter((c) => c && c.type === 'text' && typeof c.text === 'string')
          .map((c) => c.text)
          .join('');
        if (!text && msg.stopReason === 'length') state.lengthStop = { usage: msg.usage };
        if (text) {
          state.lengthStop = null;
          state.lastText = text;
          process.stdout.write(`[pi] ${text}\n`);
        }
        return;
      }
      case 'tool_execution_start': {
        state.toolCalls++;
        const args = JSON.stringify(ev.args !== undefined ? ev.args : {});
        process.stdout.write(`[tool] ${sanitizeLog(ev.toolName)} ${args.length > 160 ? args.slice(0, 160) + '…' : args}\n`);
        return;
      }
      case 'tool_execution_end':
        if (ev.isError) {
          process.stdout.write(`[tool] ${sanitizeLog(ev.toolName)} failed: ${String(ev.result || '').slice(0, 200)}\n`);
        }
        return;
      default:
        return;
    }
  } catch {
    // a transcript line must never take the run down
  }
}

// ---- one run -------------------------------------------------------------------

function resolvePrompt(unit) {
  let prompt = unit.promptText || '';
  if (!prompt && unit.promptFile) {
    try {
      const file = safeJoin(WORKSPACE, unit.promptFile);
      if (!file) throw new Error('promptFile escapes the workspace');
      prompt = fs.readFileSync(file, 'utf8');
      for (const [k, v] of Object.entries(unit.promptVars || {})) {
        prompt = prompt.replaceAll(`{{${k}}}`, v);
      }
    } catch (e) {
      return { error: `prompt read: ${e.message}` };
    }
  }
  if (!prompt) return { error: 'empty prompt' };
  return { prompt };
}

// contextIdOf reads the handle the manager sent. Prefers the current name and
// falls back to the retired one for one release.
function contextIdOf(unit) {
  return unit.runtimeContextId || unit.resumeSessionId || '';
}

// buildResourceLoader is task 2.6/2.7/2.9's one assembly point: the system
// prompt (the agent definition's body, then the unit's own `systemPrompt`,
// APPENDED per D4/S2 — resupplied on every call since neither override
// persists across a resume), pi's own AGENTS.md/CLAUDE.md auto-load turned
// OFF (task 2.9, S6), and the permission decision for every `tool_call`
// (task 2.7) answered from the composed allowlist, deny by default, with no
// path to an interactive prompt.
// `mcpHandle`, when the caller passes its own `{ toolNames, clients }`
// (mcp.js's own shape), is filled with every `mcp__<server>__<tool>` name
// the MCP extension actually registered and every `McpClient` it
// connected — `await loader.reload()` below runs that extension factory to
// completion first, so by the time this function returns, both lists are
// the caller's own: `toolNames` is what `openSession` must fold into its
// `tools:` option (`pi.registerTool()` alone never activates a tool on the
// session; see mcp.js's registerMcpTools), and `clients` is what the
// caller must close once this attempt's session ends (`attempt()` below —
// never left open past one run; see mcp.js's own note on why
// `session_shutdown` alone is not enough here).
async function buildResourceLoader(sdk, unit, grant, definitionBody, denials, mcpHandle = { toolNames: [], clients: [] }) {
  const extra = [definitionBody, unit.systemPrompt].filter(Boolean).join('\n\n');
  const extensionFactory = (pi) => {
    pi.on('tool_call', (ev) => {
      // `mcpHandle.toolNames` is read fresh on every call, by reference —
      // `registerMcpTools` (mcp.js) fills it during `loader.reload()`
      // below, before this hook can ever fire, so a correctly-registered
      // `mcp__<server>__<tool>` name is granted exactly like a built-in,
      // never falling through to "not in the composed allowlist" just
      // because `decide()` only ever knew pi's six built-in names.
      const d = decide([...grant.builtinNames, ...mcpHandle.toolNames], ev.toolName);
      if (d.allow) return undefined;
      denials.push(d.why);
      console.log(`[runtime] denied tool_call ${sanitizeLog(ev.toolName)}: ${sanitizeLog(d.why)}`);
      return { block: true, reason: `not permitted by this conversation's tool allowlist: ${d.why}` };
    });
  };
  // section 3: the one extension this image ships beyond the permission
  // hook above — connects only the servers MCP_CONFIG lists and registers
  // each tool grant.mcpPatterns permits, named mcp__<server>__<tool>.
  const mcpExtensionFactory = (pi) => registerMcpTools(pi, MCP_CONFIG, grant.mcpPatterns, undefined, undefined, mcpHandle);
  const loader = new sdk.DefaultResourceLoader({
    cwd: startDirectory(),
    agentDir: PI_AGENT_DIR,
    // task 2.9 / S6: a checkout's own AGENTS.md/CLAUDE.md is a second,
    // uncomposed prompt the manager never agreed to — turned off entirely.
    agentsFilesOverride: () => ({ agentsFiles: [] }),
    ...(extra ? { appendSystemPromptOverride: (base) => [...base, extra] } : {}),
    extensionFactories: [extensionFactory, mcpExtensionFactory],
    // The OPTIONAL pi-code package (picode.js): reads the checkout's .claude/ as
    // Claude Code does. Empty when the chart's `pi.piCode` is off, OR when
    // this unit's conversation was opened with `repoContext: omit` — PI_CODE_ENABLED
    // stays a ceiling (D5/D6): `omit` can turn pi-code off even with the env
    // on, but the env being off already means off regardless of `repoContext`.
    ...piCodeLoaderOptions(sdk, {
      agentDir: PI_AGENT_DIR,
      workspace: startDirectory(),
      env: unit.repoContext === 'omit' ? { ...process.env, PI_CODE_ENABLED: 'false' } : process.env,
    }),
    // task 3.4: load ONLY the two factories above — pi's own built-in mcp
    // extension would otherwise double-register these same mcp__ tool
    // names from its own (unused by this runtime) connection logic.
    disabledBuiltinExtensions: ['mcp'],
  });
  await loader.reload(); // a caller-supplied loader is never auto-reloaded
  return loader;
}

// openSession creates or resumes the vendor session for this unit. Minting
// happens HERE, never derived from the conversation name (same reasoning as
// every other runtime's write-once handle): `SessionManager.create` is given
// the id outright (S3), so the minted id IS the session's own id.
//
// `modelCtx` arrives as a plain parameter rather than this file reaching for
// its own module-level cache — the same reasoning copilot's `attempt()`
// takes the SDK client as a parameter: a function depending on its caller's
// explicit input, not on hidden module state, is what makes it exercisable
// directly in a test.
//
// `extraToolNames` folds into the explicit `tools:` activation list beside
// `grant.builtinNames` — `createAgentSession`'s own `tools` option, when
// given at all, becomes the session's `initialActiveToolNames` OUTRIGHT
// (confirmed live against the SDK's `sdk.js`), so an MCP tool registered on
// the resource loader's own extension but left out of this list would be
// known to pi's tool registry yet never offered to the model.
async function openSession(sdk, modelCtx, unit, grant, loader, extraToolNames = []) {
  const cwd = startDirectory();
  const base = {
    cwd,
    agentDir: PI_AGENT_DIR,
    modelRuntime: modelCtx.modelRuntime,
    model: modelCtx.model,
    tools: [...grant.builtinNames, ...extraToolNames],
    resourceLoader: loader,
  };
  const existingId = contextIdOf(unit);
  if (!existingId) {
    const id = crypto.randomUUID();
    const sessionManager = sdk.SessionManager.create(cwd, path.join(SESSIONS_ROOT, id), { id });
    const { session } = await sdk.createAgentSession({ ...base, sessionManager });
    return { session, id, resumed: false };
  }
  const sessionDir = path.join(SESSIONS_ROOT, existingId);
  const found = sdk.SessionManager.findById(cwd, existingId, sessionDir);
  if (!found) throw new Error(`no pi session file found for context ${existingId}`);
  const sessionManager = sdk.SessionManager.open(found, sessionDir, cwd);
  const { session } = await sdk.createAgentSession({ ...base, sessionManager });
  return { session, id: existingId, resumed: true };
}

// closeMcpClients ends every MCP connection this one attempt opened.
// Required rather than left to mcp.js's own `session_shutdown` listener:
// this runtime calls the bare `AgentSession.dispose()` between units
// (never the SDK's own session-replacement path), which never fires that
// event — a stdio server's child process, or an open HTTP MCP connection,
// would otherwise outlive every single run.
async function closeMcpClients(handle) {
  if (!handle || !handle.clients || !handle.clients.length) return;
  await Promise.all(handle.clients.map((c) => c.close().catch(() => {})));
}

async function attempt(sdk, modelCtx, unit, grant, definitionBody, prompt, denials = [], signal = undefined) {
  const state = {
    lastText: '', toolCalls: 0, turns: 0, errors: [], calls: newCallRecorder(),
    turnLimit: positiveInt(unit.turnLimit), limitHit: false, abort: null,
  };
  let opened;
  const mcpHandle = { toolNames: [], clients: [] };
  try {
    const loader = await buildResourceLoader(sdk, unit, grant, definitionBody, denials, mcpHandle);
    opened = await openSession(sdk, modelCtx, unit, grant, loader, mcpHandle.toolNames);
  } catch (e) {
    // The open itself failed — auth, a resume of a handle that is gone.
    // Logged AND carried as the result, so a fresh session that cannot open
    // reports why instead of an empty failure; the resume path reads
    // `openError` to tell "not found" from everything else.
    const msg = String(e.message || e);
    console.log(`[runtime] could not open the pi session: ${msg}`);
    // buildResourceLoader may have connected MCP servers even though the
    // SESSION never opened — close them here too, or a failed open leaks
    // every one of them.
    await closeMcpClients(mcpHandle);
    // No `exitCode`: the session never opened, so no run ever executed —
    // there is no process outcome to report.
    return { status: 'failed', sessionId: contextIdOf(unit) || null, result: `could not open the pi session: ${msg}`, openError: msg };
  }
  const { session, id } = opened;
  state.abort = () => session.abort();
  // A cancel from the host is an abort of the signal: stop the session, and the
  // pending prompt() settles, exactly as the turn limit's own stop does.
  const onCancel = () => { Promise.resolve().then(() => state.abort()).catch(() => {}); };
  if (signal) {
    if (signal.aborted) onCancel();
    else signal.addEventListener('abort', onCancel, { once: true });
  }
  const off = session.subscribe((ev) => onEvent(ev, state));
  logInventoryGaps(session, grant.builtinNames);
  const started = Date.now();
  let status = 'succeeded', result = '', brief = '';
  try {
    if (signal?.aborted) throw new Error('cancelled');
    await session.prompt(prompt);
    if (signal?.aborted) throw new Error('cancelled');
    if (state.limitHit) throw new Error(turnLimitResult(state));
    const raw = state.lastText || '';
    // Extracted BEFORE the host's byte cap on `result`: a brief written late
    // in a long answer must not be sliced away with the rest.
    const extracted = extractBrief(raw);
    result = extracted.text;
    brief = extracted.brief;
    if (state.errors.length && !result) { status = 'failed'; result = state.errors.join('\n'); }
    // NEVER an empty success. A turn that ends without text — a denied tool
    // call ends it, same shape as every other runtime — is reported as a
    // failure that says why.
    if (!result) {
      status = 'failed';
      result = state.lengthStop
        ? lengthStopMessage(state.lengthStop)
        : denials.length
        ? `The agent produced no answer: its tool call was denied — ${denials[denials.length - 1]}`
        : 'The agent produced no answer.';
    }
  } catch (e) {
    status = 'failed';
    result = state.limitHit ? turnLimitResult(state) : state.lastText || `run: ${String(e.message || e)}`;
  } finally {
    off();
    if (signal) signal.removeEventListener('abort', onCancel);
    try { session.dispose(); } catch {}
    // dispose() invalidates the extension context but — confirmed live —
    // never emits 'session_shutdown'; only a session-REPLACEMENT flow does
    // that, and this runtime never takes it. So mcp.js's own fallback
    // listener never fires here, and this is the one place that actually
    // closes a connection this attempt opened — every path above returns
    // before reaching it, so each is responsible for its own call (see the
    // catch above).
    await closeMcpClients(mcpHandle);
  }
  process.stdout.write(`\n=== RESULT (${status}, ${state.turns} turns, ${state.toolCalls} tool calls, ${Math.round((Date.now() - started) / 1000)}s) ===\n${result}\n`);
  return {
    status, exitCode: status === 'succeeded' ? 0 : 1, sessionId: id, result,
    ...(brief ? { brief } : {}), ...state.calls.report(),
  };
}

async function runPi(unit, signal = undefined) {
  const p = resolvePrompt(unit);
  // No `exitCode`: the prompt could not even be assembled, so nothing ran.
  if (p.error) return { status: 'failed', result: p.error };

  // `agentFile` (an absolute path, exclusive with `agent`) is used as-is
  // when present — the manager already resolved it.
  const definition = unit.agentFile
    ? agentFileDefinition(unit.agentFile, (m) => console.log(sanitizeLog(m)))
    : readAgentDefinition(WORKSPACE, unit.agent, (m) => console.log(sanitizeLog(m)));
  const allowed = composeAllowedTools(definition.tools, unit.allowedTools, unit.toolsMode);
  const grant = translate(allowed);

  const id = contextIdOf(unit);
  console.log(`\n[runtime] run ${sanitizeLog(unit.runId)}${id ? ' continue=' + sanitizeLog(id) : ''} thread=${sanitizeLog(unit.threadId ?? 'general')}`);
  console.log(`[runtime] tools agent=${sanitizeLog(unit.agent || unit.agentFile || '-')} declared=${definition.tools.length} wiring=${(unit.allowedTools || '').split(',').filter(Boolean).length} mode=${sanitizeLog(unit.toolsMode || 'merge')} -> ${sanitizeLog(allowed.length ? allowed.join(',') : '(none)')}`);
  console.log(`[runtime] pi built-ins=${sanitizeLog(grant.builtinNames.length ? grant.builtinNames.join(',') : '(none)')}`);
  console.log(`[runtime] pi-code ${piCodeEnabled() ? "on: the checkout's .claude/ is read as Claude Code reads it" : "off"}`);
  for (const s of grant.scoped) console.log(`[runtime] scoped pattern withheld: ${sanitizeLog(s)} — pi has no per-command shell narrowing, granting nothing`);
  for (const u of grant.unmapped) console.log(`[runtime] UNMAPPED pattern withheld: ${sanitizeLog(u)} — no pi equivalent, granting nothing`);
  if (grant.mcpPatterns.length) console.log(`[runtime] ${grant.mcpPatterns.length} mcp__ pattern(s) granted to the MCP extension: ${sanitizeLog(grant.mcpPatterns.join(','))}`);
  console.log(`[init] model=${PI_MODEL} provider=${PI_PROVIDER} tools=${grant.builtinNames.length}`);
  if (unit.systemPrompt) console.log(`[runtime] appending unit systemPrompt (${unit.systemPrompt.length} chars)`);
  if (unit.maxTurns) console.log(`[runtime] maxTurns=${sanitizeLog(unit.maxTurns)} requested (not enforced by this runtime)`);
  if (unit.turnLimit) console.log(`[runtime] turnLimit=${sanitizeLog(unit.turnLimit)} — enforced, the run stops there`);

  let s, ctx;
  try {
    s = await getSdk();
    ctx = await getModelContext();
  } catch (e) {
    // No `exitCode`: the client never came up, so no run ever started.
    return { status: 'failed', result: `pi sdk: ${e.message}` };
  }

  const denials = [];
  const first = await attempt(s, ctx, unit, grant, definition.body, p.prompt, denials, signal);
  if (!id) return finish(first, 'new');
  return resolveContinuity(id, first, () => attempt(s, ctx, unit, grant, definition.body, p.prompt, denials, signal));
}

// resolveContinuity decides what a RESUME's outcome reports, given the first
// attempt's result and a way to retry. Pulled out of runPi so the decision is
// testable without the SDK: any open failure re-checks the store (never
// trusting what the SDK's error text happens to say), an unreadable store
// counts as PRESENT (confirmContextMissing's own rule, so it takes the retry
// branch, never the lost one), and a failed retry is reported for what it is
// — never a continuity claim ('continued') it did not earn (task 2.8a).
async function resolveContinuity(id, first, retry, confirmOpts) {
  if (!first.openError) return finish(first, 'continued');

  if (!(await confirmContextMissing(SESSIONS_ROOT, id, confirmOpts))) {
    console.log('[runtime] context present, or the store did not answer, on re-check — retrying');
    const retried = await retry();
    if (retried.openError) {
      const { openError, ...rest } = retried;
      return { ...rest, result: `resume: ${openError}` };
    }
    return finish(retried, 'continued');
  }

  // Genuinely gone. DO NOT answer without it: a conversation without its
  // context is a new one wearing the same name and thread. Same text the
  // other runtimes use, so a person meets one message whatever executes.
  const reason =
    'the stored context for this conversation could not be reached — no session state under ' +
    `${SESSIONS_ROOT} (is /data/context backed by a volume? without one it dies with the pod)`;
  console.log(`[runtime] ${reason} — failing rather than answering without it`);
  return {
    status: 'failed',
    // No `exitCode`: the resume never opened a session, so no run executed.
    sessionId: id,
    continuity: 'unavailable',
    continuityReason: reason,
    result:
      '⚠️ **This conversation cannot be continued.**\n\n' +
      'Its stored context is no longer available, so answering now would mean answering with no ' +
      'memory of what came before — including anything already done. Start a new conversation to ' +
      `continue.\n\nReason: ${reason}`,
  };
}

function finish(out, continuity) {
  const { openError, ...rest } = out;
  return { ...rest, continuity };
}

// ---- the harness -----------------------------------------------------------------

// toReport turns runPi's outcome into the completion report: the context
// handle goes out under its contract name, and nothing else is renamed. The
// host adds `runId`, trims the report to the published bounds and serves it.
function toReport(out) {
  const { sessionId, ...rest } = out;
  return { ...rest, ...(sessionId ? { runtimeContextId: sessionId } : {}) };
}

// runUnit: a unit that throws (a bug, an SDK error) FAILS THAT RUN with a
// reason rather than take the whole pod process down — the next unit must
// still run. The workspace itself is no longer this process's concern:
// workspace-sync populates it before this pod ever starts.
async function runUnit(unit, signal) {
  try {
    return await runPi(unit, signal);
  } catch (e) {
    console.error(`[runtime] run ${sanitizeLog(unit.runId)}: ${e.message}`);
    return { status: 'failed', result: `run failed: ${e.message}` };
  }
}

// createHarness is the whole vendor surface the runtime-host library sees.
// There is no session to keep between units: each unit opens (or resumes) its
// own pi session, from the context volume, as before.
//
// ready() answers once the state directory exists, so a unit can be resumed
// or minted. The durable context's own restore belongs to the context-sync
// sidecar, not to this process.
function createHarness() {
  return {
    async ready() {
      fs.mkdirSync(SESSIONS_ROOT, { recursive: true });
    },
    async execute(unit, { signal } = {}) {
      return toReport(await runUnit(unit, signal));
    },
  };
}

// loadHost resolves the shared library: installed beside this file's
// node_modules in the image (see the Dockerfile), or the repository copy in a
// checkout.
function loadHost() {
  try {
    return require('agentops-runtime-host');
  } catch (e) {
    if (e.code !== 'MODULE_NOT_FOUND') throw e;
    return require('../host/node');
  }
}

module.exports = {
  modelEntry,
  enforceTurnLimit, turnLimitResult,
  lengthStopMessage,
  positiveInt,
  onEvent, resolvePrompt, contextIdOf,
  buildResourceLoader, openSession, attempt, runPi, finish, resolveContinuity,
  extractBrief, logInventoryGaps, getSdk, getModelContext, closeMcpClients,
  createHarness, toReport, runUnit, loadHost,
  SESSIONS_ROOT, WORKSPACE, START_DIR, startDirectory, PI_AGENT_DIR,
};

if (require.main === module) {
  // PID 1 GETS NO DEFAULT SIGNAL HANDLING. `node` is the container's
  // entrypoint, so a SIGTERM the kubelet sends on pod deletion is IGNORED
  // unless handled — and the pod then sits in Terminating for the whole
  // grace period, holding its conversation's slot and its name. Verified on
  // the other three Node runtimes: 120 seconds, every deletion. Exit
  // promptly; an inflight run is lost either way, and the manager re-runs
  // its input on the next pod.
  for (const sig of ['SIGTERM', 'SIGINT']) {
    process.on(sig, () => {
      console.log(`[runtime] ${sig} — exiting`);
      process.exit(0);
    });
  }

  const host = loadHost().createHost({ harness: createHarness(), addr: process.env.RUN_API_ADDR });
  // javascript:S7785 wants top-level `await` here instead. Real top-level
  // await is an ESM feature and is a SyntaxError in a CommonJS module
  // (declared `"type": "commonjs"` in package.json) -- converting this file
  // and everything it requires to ESM is a far larger change than this line
  // justifies. NOSONAR rather than a real fix, same as every other runtime.
  host.listen().then(({ host: h, port }) => { // NOSONAR
    console.log(`[runtime] pi runtime — run API on ${h}:${port} workspace=${WORKSPACE} start=${startDirectory()} state=${SESSIONS_ROOT}`);
  }).catch((e) => {
    console.error(`[runtime] could not serve the run API: ${e.message}`);
    process.exit(1);
  });
}
