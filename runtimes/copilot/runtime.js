// agentops copilot agent runtime — implements the AgentRuntime /work contract:
//   1. long-poll  GET  $CONTROL_URL/work?convo=$CONVO_ID&pod=$POD_NAME&wait=25
//   2. run GitHub Copilot (through its SDK, in-process) against the
//      already-populated workspace at WORKSPACE, streaming a formatted
//      transcript to STDOUT
//   3. report     POST $CONTROL_URL/work/done
//   4. exit 0 after RUNTIME_IDLE_TTL_M minutes without work
//
// multi-repo-workspace moved cloning into the `workspace-sync` init
// container, ahead of this process ever starting — this runtime holds no
// git credential and runs no clone/fetch of its own. It reads WORKSPACE
// (always set) and START_DIR (set only when the conversation's
// `workingDir` resolves), and a work unit's `agentFile` (an absolute path,
// exclusive with `agent`) names the definition to read instead of
// resolving `agent` under WORKSPACE itself.
//
// THE THIRD RUNTIME, and the first whose vendor owns its own tool vocabulary,
// its own agent-definition format and its own session store. Every one of
// those is translated HERE — vocabulary.js, tools.js, mcp.js — and none of it
// reaches a CRD. A Pipeline binds the same toolsets it binds for claude.
//
// THE CONTEXT HANDLE IS MINTED HERE. The SDK accepts a caller-chosen session
// id, so `runtimeContextId` is an id this process generated and the vendor's
// state lives under $COPILOT_HOME/session-state/<id>/ — which is $HOME/.copilot,
// the CONTEXT volume or the pod-local copy context-sync restores. The bundle
// declares that path; this file assumes nothing else about it.

'use strict';

const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const { agentDeclaredTools, agentFileDeclaredTools, composeAllowedTools, safeJoin, sanitizeLog } = require('./tools');
const { translate, decide, inventoryGaps } = require('./vocabulary');
const { loadMcpServers } = require('./mcp');
const { confirmContextMissing } = require('./continuity');
const { newCallRecorder, extractBrief } = require('./report');
const { createTraceSender } = require('./trace');

const CONTROL_URL = process.env.CONTROL_URL || '';
const CONVO_ID = process.env.CONVO_ID || '';
const POD_NAME = process.env.POD_NAME || '';
const TTL_MS = (Number.parseInt(process.env.RUNTIME_IDLE_TTL_M || '10', 10)) * 60 * 1000;
const WORKSPACE = process.env.WORKSPACE || '/workspace';
// START_DIR is only ever set by the manager when the conversation's
// `workingDir` resolves — absent means start in WORKSPACE itself.
const START_DIR = process.env.START_DIR || '';
const MCP_CONFIG = process.env.MCP_CONFIG || '/etc/agentops/mcp.json';
const HOME = process.env.HOME || '/data/context';
// COPILOT_HOME is the SDK's own name for its state root. Set explicitly so the
// path the bundle declares to context-sync and the path the runtime writes are
// one string, decided in one place.
const COPILOT_HOME = process.env.COPILOT_HOME || path.join(HOME, '.copilot');
const SESSIONS_DIR = path.join(COPILOT_HOME, 'session-state');
const COPILOT_GITHUB_TOKEN = process.env.COPILOT_GITHUB_TOKEN || '';
const COPILOT_MODEL = process.env.COPILOT_MODEL || '';
// One run's wall-clock ceiling. The unit's maxTurns has no Copilot equivalent
// (see runCopilot), so this and the optional credit budget are what bound it.
const RUN_TIMEOUT_MS = (Number.parseInt(process.env.COPILOT_RUN_TIMEOUT_S || '3600', 10)) * 1000;
// BYOK: the SDK's `provider` config, verbatim — an install that fronts its
// own model endpoint sets it, and it bypasses Copilot API authentication.
const PROVIDER = (() => {
  const raw = process.env.COPILOT_PROVIDER_JSON || '';
  if (!raw) return null;
  try { return JSON.parse(raw); } catch (e) { console.error(`[runtime] COPILOT_PROVIDER_JSON is not JSON: ${e.message}`); process.exit(1); }
})();
const MAX_AI_CREDITS = (() => {
  const v = Number(process.env.COPILOT_MAX_AI_CREDITS || '');
  return Number.isFinite(v) && v > 0 ? v : 0;
})();

// Guarded on require.main so this file can be `require()`d by its own test
// suite -- coverage's only way to reach the functions below -- without also
// exiting the test process, installing real signal handlers on it, or
// starting the network loop at the bottom.
if (require.main === module) {
if (!CONTROL_URL || !CONVO_ID) {
  console.error('[runtime] CONTROL_URL and CONVO_ID are required');
  process.exit(1);
}
if (!COPILOT_GITHUB_TOKEN && !PROVIDER) {
  // Fail at START, not on the first run: a missing credential is a wiring
  // fact, and a pod that polls for work it can never do looks healthy.
  console.error('[runtime] COPILOT_GITHUB_TOKEN is required (the bundle projects it from its credential Secret)');
  process.exit(1);
}
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// startDirectory is where the agent starts (D7): START_DIR when the
// conversation's `workingDir` resolved one, WORKSPACE otherwise.
function startDirectory() {
  return START_DIR || WORKSPACE;
}

// ---- the SDK client ---------------------------------------------------------

let sdk = null;
let client = null;

// Loaded lazily so the unit tests can require the modules beside this file
// without the SDK — the SDK bundles a 300 MB CLI, and a test suite that needs
// it is a test suite that does not run.
async function getClient() {
  if (client) return client;
  sdk = sdk || (await import('@github/copilot-sdk'));
  // mode "empty" is the SDK's multi-tenant posture: no session telemetry, no
  // cross-session store, no skills, no memory, custom instructions skipped,
  // and every session MUST state availableTools — which is exactly the rule
  // this runtime enforces anyway.
  client = new sdk.CopilotClient({
    mode: 'empty',
    baseDirectory: COPILOT_HOME,
    workingDirectory: startDirectory(),
    ...(COPILOT_GITHUB_TOKEN ? { gitHubToken: COPILOT_GITHUB_TOKEN } : {}),
    useLoggedInUser: false,
    logLevel: process.env.COPILOT_LOG_LEVEL || 'warning',
  });
  await client.start();
  return client;
}

// checkInventory logs every mapped built-in the runtime did not register. A
// wire name is a vendor fact that moves; a wrong one must surface on every
// run, not just the first — a server bound after the pod started, or a
// toolset re-wired mid-conversation, changes what this process should warn
// about between one work unit and the next.
async function checkInventory(available) {
  try {
    const c = await getClient();
    // WITH A MODEL, always: the model-less catalog names `str_replace_editor`
    // where every real session registers `view`/`create`/`edit`, and warned
    // about a tool that was working — verified live. `auto` is what a session
    // naming no model resolves to.
    const list = await c.rpc.tools.list({ model: COPILOT_MODEL || 'auto' });
    const names = new Set((list && (list.tools || list)) .map((t) => t.name).filter(Boolean));
    for (const f of available) {
      if (!f.startsWith('builtin:')) continue;
      const n = f.slice('builtin:'.length);
      if (!names.has(n)) console.log(`[runtime] WARNING: mapped built-in "${n}" is not registered by this Copilot runtime — the mapping is stale`);
    }
  } catch (e) {
    console.log(`[runtime] built-in inventory check skipped: ${e.message}`);
  }
}

// ---- transcript -------------------------------------------------------------

// emitTrace feeds the optional trace sender (runtime-trace) from the same
// event stream onEvent already folds into the transcript — read-only, never
// changing what onEvent itself records (RT-8). Confirmed live against the
// installed @github/copilot-sdk 1.0.11's generated/session-events.d.ts:
// `assistant.message_delta`/`assistant.reasoning_delta` carry the genuine
// incremental text/reasoning chunks the `streaming: true` session config
// above turns on, and `tool.execution_start`/`tool.execution_partial_result`/
// `tool.execution_complete` carry the tool's real arguments and output —
// `tool.execution_partial_result`'s `partialOutput` is always emitted,
// independent of `streaming` (the SDK's own doc scopes that flag to
// assistant message/reasoning chunks only). No synthesized kind: a tool
// call with no partial result never gets a `tool.update` (RT-7).
function emitTrace(trace, ev) {
  const d = ev.data || {};
  switch (ev.type) {
    case 'assistant.message_delta':
      if (typeof d.deltaContent === 'string') trace.text(d.deltaContent);
      return;
    case 'assistant.reasoning_delta':
      if (typeof d.deltaContent === 'string') trace.thinking(d.deltaContent);
      return;
    case 'tool.execution_start':
      trace.toolStart(d.toolCallId, d.toolName, JSON.stringify(d.arguments !== undefined ? d.arguments : {}));
      return;
    case 'tool.execution_partial_result':
      if (typeof d.partialOutput === 'string') trace.toolUpdate(d.toolCallId, d.partialOutput);
      return;
    case 'tool.execution_complete':
      trace.toolEnd(d.toolCallId, d.success === true, (d.result && typeof d.result.content === 'string') ? d.result.content : '');
      return;
    default:
  }
}

function onEvent(ev, state) {
  try {
    if (state.calls) state.calls.note(ev);
    // runtime-trace: guarded on `state.trace` the same way, so a caller that
    // never built one (every existing onEvent test) is unaffected.
    if (state.trace) emitTrace(state.trace, ev);
    switch (ev.type) {
      case 'session.start':
      case 'session.resume':
        return;
      case 'assistant.message':
        if (ev.data && typeof ev.data.content === 'string' && ev.data.content) {
          state.lastText = ev.data.content;
          process.stdout.write(`[copilot] ${ev.data.content}\n`);
        }
        return;
      case 'tool.execution_start': {
        const args = JSON.stringify(ev.data && ev.data.arguments !== undefined ? ev.data.arguments : {});
        const name = ev.data && ev.data.toolName;
        if (ev.data && ev.data.toolCallId) state.toolNames.set(ev.data.toolCallId, name);
        process.stdout.write(`[tool] ${name} ${args.length > 160 ? args.slice(0, 160) + '…' : args}\n`);
        state.toolCalls++;
        return;
      }
      case 'tool.execution_complete':
        if (ev.data && ev.data.success === false && ev.data.error) {
          const name = state.toolNames.get(ev.data.toolCallId) || ev.data.toolCallId || '';
          process.stdout.write(`[tool] ${name} failed: ${String(ev.data.error.message || '').slice(0, 200)}\n`);
        }
        return;
      case 'session.error':
        state.errors.push(String((ev.data && (ev.data.message || ev.data.error)) || 'session error'));
        process.stdout.write(`[error] ${state.errors[state.errors.length - 1]}\n`);
        return;
      case 'assistant.usage':
        state.turns++;
        return;
      default:
        return;
    }
  } catch {
    // a transcript line must never take the run down
  }
}

// ---- one run -----------------------------------------------------------------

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

function sessionConfig(unit, grant, mcp, denials) {
  // ALWAYS an explicit allowlist, even []: nothing is substituted for a
  // composition that produced nothing, and Copilot's own "no declaration means
  // everything" never gets a chance to apply.
  const cfg = {
    workingDirectory: startDirectory(),
    availableTools: grant.available,
    // runtime-trace: ON, so assistant.message_delta/assistant.reasoning_delta
    // fire for the trace sender to tap. Confirmed against the installed
    // @github/copilot-sdk 1.0.11 (its own README, "Streaming" section): the
    // flag only ADDS those two ephemeral delta event types — "the final
    // assistant.message and assistant.reasoning events are always sent
    // regardless of streaming setting" — so the reply this runtime already
    // extracts from the final assistant.message is unaffected (RT-8), and
    // the flag's own doc comment scopes it to "assistant message and
    // reasoning chunks" only, never tool execution or permission handling.
    streaming: true,
    enableConfigDiscovery: false,
    skipCustomInstructions: true,
    mcpServers: mcp.servers,
    onPermissionRequest: (request) => {
      const d = decide(grant, request);
      if (!d.allow) { console.log(`[runtime] denied ${request.kind}: ${d.why}`); denials.push(d.why); }
      // `reject` and `approve-once` are the runtime's vocabulary; `deny` is
      // refused as malformed and fails the call as an ERROR, which reads as
      // a denial but is not one. The feedback is what the model is told.
      return d.allow ? { kind: 'approve-once' } : { kind: 'reject', feedback: `not permitted by this conversation's tool allowlist: ${d.why}` };
    },
  };
  if (COPILOT_MODEL) cfg.model = COPILOT_MODEL;
  if (PROVIDER) cfg.provider = PROVIDER;
  if (MAX_AI_CREDITS) cfg.sessionLimits = { maxAiCredits: MAX_AI_CREDITS };
  // Inline role text from a repo-less profile, APPENDED to the runtime's own
  // system prompt exactly as --append-system-prompt does one runtime over. The
  // SDK does not persist it, so it is supplied on create AND on resume.
  if (unit.systemPrompt) cfg.systemMessage = { mode: 'append', content: unit.systemPrompt };
  return cfg;
}

// openSession creates or resumes the vendor session for this unit.
async function openSession(c, unit, cfg) {
  const id = contextIdOf(unit);
  if (id) return { session: await c.resumeSession(id, cfg), id, resumed: true };
  // MINTED, never derived: encoding the conversation name would make the
  // handle reproducible, which quietly re-introduces write-once semantics.
  const fresh = crypto.randomUUID();
  return { session: await c.createSession({ ...cfg, sessionId: fresh }), id: fresh, resumed: false };
}

async function attempt(c, unit, cfg, prompt, denials = []) {
  const state = {
    lastText: '', toolCalls: 0, turns: 0, errors: [], toolNames: new Map(), calls: newCallRecorder(),
    // runtime-trace: one sender per ATTEMPT, matching `calls` — a resumed
    // retry after a failed open (resolveContinuity) never queued anything on
    // the first attempt's sender, so starting a second one at seq 1 repeats
    // no sequence a subscriber already saw.
    trace: createTraceSender(CONTROL_URL, CONVO_ID, unit.runId),
  };
  let opened;
  try {
    opened = await openSession(c, unit, cfg);
  } catch (e) {
    // The open itself failed — auth, the CLI, a resume of a handle that is
    // gone. Logged AND carried as the result, so a fresh session that cannot
    // open reports why instead of an empty failure; the resume path reads
    // `openError` to tell "not found" from everything else.
    const msg = String(e.message || e);
    console.log(`[runtime] could not open the Copilot session: ${msg}`);
    state.trace.end();
    // No `exitCode`: the session never opened, so no run ever executed —
    // there is no process outcome to report.
    return { status: 'failed', sessionId: contextIdOf(unit) || null, result: `could not open the Copilot session: ${msg}`, openError: msg };
  }
  const { session, id } = opened;
  const off = session.on((ev) => onEvent(ev, state));
  const started = Date.now();
  let status = 'succeeded', result = '', brief = '';
  try {
    const ev = await session.sendAndWait({ prompt }, RUN_TIMEOUT_MS);
    const raw = (typeof ev?.data?.content === 'string' ? ev.data.content : state.lastText) || '';
    // Extracted BEFORE the 2000-char cap below: a brief written late in a
    // long answer must not be sliced away with the rest.
    const extracted = extractBrief(raw);
    result = extracted.text;
    brief = extracted.brief;
    if (state.errors.length && !result) { status = 'failed'; result = state.errors.join('\n'); }
    // NEVER an empty success. A turn that ends without text — a rejected tool
    // call ends it, verified — is reported as a failure that says why.
    if (!result) {
      status = 'failed';
      result = denials.length
        ? `The agent produced no answer: its tool call was denied — ${denials[denials.length - 1]}`
        : 'The agent produced no answer.';
    }
  } catch (e) {
    status = 'failed';
    result = state.lastText || `run: ${String(e.message || e)}`;
  } finally {
    off();
    try { await session.disconnect(); } catch {}
    // runtime-trace (RT-6): the run has already settled by the time this
    // runs, so stopping the sender here can never delay it — one last
    // fire-and-forget flush of whatever was still buffered, then no more.
    state.trace.end();
  }
  process.stdout.write(`\n=== RESULT (${status}, ${state.turns} turns, ${state.toolCalls} tool calls, ${Math.round((Date.now() - started) / 1000)}s) ===\n${result}\n`);
  return { status, exitCode: status === 'succeeded' ? 0 : 1, sessionId: id, result: result.slice(0, 2000), ...(brief ? { brief } : {}), ...state.calls.report() };
}

async function runCopilot(unit) {
  const p = resolvePrompt(unit);
  // No `exitCode`: the prompt could not even be assembled, so nothing ran.
  if (p.error) return { status: 'failed', result: p.error };

  // `agentFile` (an absolute path, exclusive with `agent`) is used as-is
  // when present — the manager already resolved it.
  const declared = unit.agentFile
    ? agentFileDeclaredTools(unit.agentFile, (m) => console.log(sanitizeLog(m)))
    : agentDeclaredTools(WORKSPACE, unit.agent, (m) => console.log(sanitizeLog(m)));
  const allowed = composeAllowedTools(declared, unit.allowedTools, unit.toolsMode);
  const grant = translate(allowed);
  const mcp = loadMcpServers(MCP_CONFIG);

  const id = contextIdOf(unit);
  console.log(`\n[runtime] run ${sanitizeLog(unit.runId)}${id ? ' continue=' + sanitizeLog(id) : ''} thread=${sanitizeLog(unit.threadId ?? 'general')}`);
  console.log(`[runtime] tools agent=${sanitizeLog(unit.agent || unit.agentFile || '-')} declared=${declared.length} wiring=${(unit.allowedTools || '').split(',').filter(Boolean).length} mode=${sanitizeLog(unit.toolsMode || 'merge')} -> ${sanitizeLog(allowed.length ? allowed.join(',') : '(none)')}`);
  console.log(`[runtime] copilot available=${sanitizeLog(grant.available.length ? grant.available.join(',') : '(none)')}${grant.shell ? ` shell=${grant.shell.all ? 'any' : sanitizeLog(grant.shell.prefixes.map((x) => `"${x} *"`).join('|'))}` : ''}`);
  for (const u of grant.unmapped) console.log(`[runtime] UNMAPPED pattern withheld: ${sanitizeLog(u)} — no Copilot equivalent, granting nothing`);
  for (const r of grant.refused) console.log(`[runtime] REFUSED per-server wildcard: ${sanitizeLog(r)} — Copilot admits mcp:* or an exact name, and mcp:* would grant every bound server`);
  for (const f of mcp.failed) console.log(`[runtime] MCP server "${f.name}" not registered: ${f.reason}`);
  console.log(`[init] model=${COPILOT_MODEL || 'default'} tools=${grant.available.length} mcp=${Object.keys(mcp.servers).join(',') || '-'}`);
  if (unit.systemPrompt) console.log(`[runtime] appending system prompt (${unit.systemPrompt.length} chars)`);
  // maxTurns bounds a claude run; Copilot's nearest control is a credit budget,
  // not a turn count. Logged, never faked as enforced.
  if (unit.maxTurns) console.log(`[runtime] maxTurns=${sanitizeLog(unit.maxTurns)} requested (not enforced by this runtime; ${MAX_AI_CREDITS ? `maxAiCredits=${MAX_AI_CREDITS}` : 'no credit cap'}, run timeout ${RUN_TIMEOUT_MS / 1000}s)`);
  // The manager's hard turn ceiling has no Copilot equivalent either, so it is
  // said out loud rather than silently ignored.
  if (unit.turnLimit) console.log(`[runtime] turnLimit=${sanitizeLog(unit.turnLimit)} requested (NOT enforced: Copilot exposes no turn count; run timeout ${RUN_TIMEOUT_MS / 1000}s)`);

  let c;
  try {
    c = await getClient();
  } catch (e) {
    // No `exitCode`: the client never came up, so no run ever started.
    return { status: 'failed', result: `copilot sdk: ${e.message}` };
  }
  await checkInventory(grant.available);
  for (const gap of inventoryGaps(grant.mcpServerNames, new Set(Object.keys(mcp.servers)))) {
    console.log(`[runtime] WARNING: ${gap}`);
  }
  const denials = [];
  const cfg = sessionConfig(unit, grant, mcp, denials);

  const first = await attempt(c, unit, cfg, p.prompt, denials);
  if (!id) return finish(first, 'new');
  return resolveContinuity(id, first, () => attempt(c, unit, cfg, p.prompt, denials));
}

// resolveContinuity decides what a RESUME's outcome reports, given the first
// attempt's result and a way to retry. Pulled out of runCopilot so the
// decision is testable without the Copilot SDK: any open failure re-checks
// the store (never trusting what the SDK's error text happens to say), an
// unreadable store counts as PRESENT (confirmContextMissing's own rule, so it
// takes the retry branch, never the lost one), and a failed retry is reported
// for what it is — never a continuity claim ('continued') it did not earn.
//
// `confirmOpts` threads straight through to confirmContextMissing, exactly as
// that module's own tests use it, so a test here needs no real delay either.
async function resolveContinuity(id, first, retry, confirmOpts) {
  if (!first.openError) return finish(first, 'continued');

  if (!(await confirmContextMissing(SESSIONS_DIR, id, confirmOpts))) {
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
    `${SESSIONS_DIR} (is /data/context backed by a volume? without one it dies with the pod)`;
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

// ---- the loop ----------------------------------------------------------------

// module.exports precedes the main loop so a test can `require()` this file
// for its pure/subprocess-driving pieces without the IIFE below ever running
// — that only happens when this file is the process entry point.
module.exports = {
  onEvent, emitTrace, resolvePrompt, contextIdOf,
  sessionConfig, finish, resolveContinuity, attempt,
  SESSIONS_DIR, WORKSPACE, START_DIR, startDirectory, COPILOT_HOME,
};

// Extracted to a NAMED top-level function rather than left as an inline
// IIFE body: SonarCloud's javascript:S3776 (cognitive complexity) charges a
// nested function literal's control flow to the ENCLOSING function, so
// wrapping it in a closure (or `t.Run`-style callback) does not reset the
// score. A plain call is not a nesting-increasing construct, so the guarded
// `void runLoop()` below costs nothing -- MEASURED: adding `void` to the
// previous inline IIFE (for javascript:S9383, above) touched this
// function's first line and made SonarCloud count its PRE-EXISTING
// complexity as new code, failing new_maintainability_rating on a change
// that added no control flow here.
// A `fetch` that cannot reach $CONTROL_URL, or a long-poll that came back
// empty, is ordinary — the caller just polls again. `undefined` means
// "nothing to do this iteration", never an error.
async function pollNextUnit() {
  let res;
  try {
    res = await fetch(`${CONTROL_URL}/work?convo=${encodeURIComponent(CONVO_ID)}&pod=${encodeURIComponent(POD_NAME)}&wait=25`);
  } catch { await sleep(5000); return undefined; }
  if (res.status === 204) return undefined;
  if (!res.ok) { await sleep(5000); return undefined; }
  try { return await res.json(); } catch { return undefined; }
}

// 408 (timeout) and 429 (rate limit) are themselves transient, not a verdict
// on the report's content, so they keep the bounded retry below rather than
// being treated as the definitive rejection every OTHER 4xx is.
const TRANSIENT_4XX = new Set([408, 429]);

// Retries for up to ten minutes (60 * 10s) rather than failing the run: the
// manager's own outage must not discard a result Copilot already produced.
// A DEFINITIVE 4xx is different — resending the same bytes cannot change the
// manager's verdict, so retrying would only block the poll loop. Every
// undelivered report leaves a log line carrying the status and body (or the
// transport error), so nothing is dropped silently.
async function reportDone(unit, out) {
  // The handle under BOTH names for one release: the current one, and the
  // retired spelling so this image also works against an older manager.
  const { sessionId, ...rest } = out;
  const done = {
    convo: CONVO_ID,
    runId: unit.runId,
    ...rest,
    ...(sessionId ? { runtimeContextId: sessionId, sessionId } : {}),
  };
  const body = JSON.stringify(done);
  let lastFailure = 'no attempt reached a response';
  for (let i = 0; i < 60; i++) {
    let r;
    try {
      r = await fetch(`${CONTROL_URL}/work/done`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body });
    } catch (e) {
      lastFailure = `transport error: ${e.message}`;
      await sleep(10000);
      continue;
    }
    if (r.ok) return;
    if (r.status >= 400 && r.status < 500 && !TRANSIENT_4XX.has(r.status)) {
      // The body is the control plane's text, not ours: strip control
      // characters so it cannot forge a log line.
      const text = (await r.text().catch(() => '')).replace(/[\x00-\x1f\x7f]+/g, ' ');
      console.error(`[runtime] work/done refused permanently (${r.status}): ${text} — not retrying, resuming polling`);
      return;
    }
    lastFailure = `status ${r.status}`;
    await sleep(10000);
  }
  console.error(`[runtime] work/done still undelivered after the retry budget — ${lastFailure}, resuming polling`);
}

// Exported alongside the module.exports object above rather than folded
// into it: both are declared below that object (function hoisting makes
// either position work), and a second, small assignment here keeps them
// visually beside the loop code they test.
module.exports.pollNextUnit = pollNextUnit;
module.exports.reportDone = reportDone;

// A unit that throws (a bug, an SDK error) must FAIL THAT RUN with a reason
// rather than take the whole pod process down — the next poll must still
// happen. The workspace itself is no longer this process's concern:
// workspace-sync populates it before this pod ever starts.
async function runUnit(unit) {
  try {
    return await runCopilot(unit);
  } catch (e) {
    console.error(`[runtime] run ${sanitizeLog(unit.runId)}: ${e.message}`);
    return { status: 'failed', result: `run failed: ${e.message}` };
  }
}

async function runLoop() {
  console.log(`[runtime] copilot runtime — convo=${CONVO_ID} pod=${POD_NAME} ttl=${TTL_MS / 60000}m workspace=${WORKSPACE} start=${startDirectory()} state=${SESSIONS_DIR}`);

  let lastWork = Date.now();
  let idle = false;
  while (!idle) {
    if (Date.now() - lastWork > TTL_MS) {
      console.log('[runtime] idle TTL reached — exiting');
      try { if (client) await client.stop(); } catch {}
      idle = true;
      continue;
    }
    const unit = await pollNextUnit();
    if (!unit) continue;
    lastWork = Date.now();
    // Strictly serial per conversation: one inflight unit, so the await in
    // the loop is the invariant, not an oversight.
    const out = await runUnit(unit); // NOSONAR
    lastWork = Date.now();
    await reportDone(unit, out); // NOSONAR
  }
  process.exit(0);
}

if (require.main === module) {
  // PID 1 GETS NO DEFAULT SIGNAL HANDLING. `node` is the container's
  // entrypoint, so a SIGTERM the kubelet sends on pod deletion is IGNORED
  // unless handled — and the pod then sits in Terminating for the whole
  // grace period, holding its conversation's slot and its name. Verified:
  // 120 seconds, every deletion. Exit promptly; an inflight run is lost
  // either way, and the manager re-runs its input on the next pod.
  for (const sig of ['SIGTERM', 'SIGINT']) {
    process.on(sig, () => {
      console.log(`[runtime] ${sig} — exiting`);
      const done = () => process.exit(0);
      if (client) client.stop().then(done, done); else done();
      setTimeout(done, 5000).unref();
    });
  }

  // javascript:S7785 wants top-level `await` here instead. Real top-level
  // await is an ESM feature and is a SyntaxError in a CommonJS module
  // (declared `"type": "commonjs"` in package.json) -- converting this file
  // and everything it requires to ESM is a far larger change than this line
  // justifies. NOSONAR rather than a real fix.
  void runLoop(); // NOSONAR
}
