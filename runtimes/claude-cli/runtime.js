// agentops claude agent runtime (the CLI shape) — a HARNESS behind the shared
// runtime-host library (runtimes/host/node), which serves the run API on
// RUN_API_ADDR:
//   1. the host calls ready(), then execute(unit, { signal }) once per unit
//   2. execute() spawns `claude` against the profile's repo checkout,
//      streaming a formatted transcript to STDOUT (pod logs / VictoriaLogs),
//      and returns the completion report
//   3. the host trims the report to the published bounds and serves it
//
// This process never polls the manager, never heartbeats, times nothing out
// and decides no idle exit: the input-consumer container claims the work,
// renews it, bounds a run, reports it and shuts this process down. A cancel
// arrives as the signal's abort and stops the spawned CLI (TERM, then KILL).
//
// The workspace at WORKSPACE (/workspace) arrives already populated —
// multi-repo-workspace moves cloning into the `workspace-sync` init
// container, ahead of this process ever starting. This runtime holds no
// git credential and runs no clone/fetch of its own; it reads WORKSPACE
// (always set) and START_DIR (set only when the conversation's
// `workingDir` resolves) to learn where the agent starts, and a work
// unit's `agentFile` (an absolute path, exclusive with `agent`) names the
// definition to read instead of resolving `agent` under WORKSPACE itself.

'use strict';

const { spawn } = require('child_process');
const fs = require('fs');
const { agentDeclaredTools, agentFileDeclaredTools, composeAllowedTools, safeJoin, sanitizeLog, resolveBin, buildClaudeArgs, logUngrantedTools } = require('./tools');
const { DEFAULT_LIMIT, newSpinWatch, noteToolUse, spinMessage, discardedNotice } = require('./spin');
const { newCallRecorder } = require('./report');

const WORKSPACE = process.env.WORKSPACE || '/workspace';
// START_DIR is only ever set by the manager when the conversation's
// `workingDir` resolves — absent means start in WORKSPACE itself.
const START_DIR = process.env.START_DIR || '';
const MCP_CONFIG = process.env.MCP_CONFIG || '/etc/agentops/mcp.json';
// How many identical unparsable tool calls in a row end a run. 0 disables the
// breaker entirely, which is a decision an install can make and this file will
// not make for it.
const SPIN_LIMIT = (() => {
  const v = Number.parseInt(process.env.RUNTIME_UNPARSED_REPEAT_LIMIT || '', 10);
  return Number.isFinite(v) && v >= 0 ? v : DEFAULT_LIMIT;
})();

const CLAUDE_BIN = resolveBin('claude');

// startDirectory is where the agent starts (D7): START_DIR when the
// conversation's `workingDir` resolved one, WORKSPACE otherwise.
function startDirectory() {
  return START_DIR || WORKSPACE;
}

// extractBrief pulls a standalone `<brief>...</brief>` block (format.md) out of
// the agent's final text, mirroring the block grammar's own recognition rule —
// the tag alone on its own line — closely enough for this one tag, without
// pulling in the full parser channels/telegram and the console each carry for
// the tags a reader actually sees. `brief` is a CONTRACT FIELD, never a
// displayed section, so it is removed from what becomes `result`.
function extractBrief(text) {
  const m = /^<brief>[ \t]*\r?\n([\s\S]*?)\r?\n^<\/brief>[ \t]*(?:\r?\n)*/m.exec(text);
  if (!m) return { text, brief: '' };
  // The runtime-host library bounds it (512 bytes) with every other field.
  const brief = m[1].trim().replace(/\s+/g, ' ');
  return { text: (text.slice(0, m.index) + text.slice(m.index + m[0].length)).trim(), brief };
}

// Turn one stream-json event into a compact human-readable log line.
function formatEvent(ev, rawLine) {
  try {
    if (ev.type === 'system' && ev.subtype === 'init') {
      return `[init] model=${ev.model} tools=${(ev.tools || []).length} mcp=${(ev.mcp_servers || []).map((s) => `${s.name}:${s.status}`).join(',')}\n`;
    }
    if (ev.type === 'assistant') {
      return (ev.message?.content || []).map((b) => {
        if (b.type === 'text') return `[claude] ${b.text}\n`;
        if (b.type === 'tool_use') {
          const input = JSON.stringify(b.input || {});
          return `[tool] ${b.name} ${input.length > 160 ? input.slice(0, 160) + '…' : input}\n`;
        }
        return '';
      }).join('');
    }
    if (ev.type === 'result') {
      return `\n=== RESULT (${ev.subtype}, ${ev.num_turns} turns, ${Math.round((ev.duration_ms || 0) / 1000)}s) ===\n${ev.result || ''}\n`;
    }
    return '';
  } catch {
    return rawLine + '\n';
  }
}

function runClaude(unit, signal = undefined) {
  return new Promise((resolve) => {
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
        // No process ever ran — exitCode is OMITTED rather than a stand-in
        // like -1, which would read as a real (if unusual) process exit.
        return resolve({ status: 'failed', result: `prompt read: ${e.message}` });
      }
    }
    if (!prompt) return resolve({ status: 'failed', result: 'empty prompt' });

    // The work unit carries the WIRING's tools and the mode; the agent's own
    // definition carries the rest, and only this process can read it.
    // `agentFile` (an absolute path, exclusive with `agent`) is used as-is
    // when present — the manager already resolved it.
    const declared = unit.agentFile
      ? agentFileDeclaredTools(unit.agentFile, (m) => console.log(sanitizeLog(m)))
      : agentDeclaredTools(WORKSPACE, unit.agent, (m) => console.log(sanitizeLog(m)));
    const allowed = composeAllowedTools(declared, unit.allowedTools, unit.toolsMode);

    // --allowedTools is passed ALWAYS, even empty: nothing is substituted for
    // an allowlist nobody declared. --permission-mode dontAsk makes an
    // unlisted tool a denial the model is told about, instead of a permission
    // prompt — in a pod there is nobody to answer one, so it would hang until
    // the run timeout and report nothing.
    //
    // Note the composition happens HERE and not via --agent: passing --agent
    // would re-apply the definition's list as an availability intersection,
    // which silently defeats overwrite and drops any merged tool the agent did
    // not declare. The lane templates name the agent in the prompt instead.
    // Inline role text from a repo-less profile. APPENDED, so the runtime's own
    // system prompt survives — and it says nothing about tools: the allowlist
    // above is the only permission authority. Argv shape (including the
    // jssecurity:S6350 fix) lives in tools.js's buildClaudeArgs, asserted
    // directly there.
    const args = buildClaudeArgs({
      contextId: contextIdOf(unit),
      systemPrompt: unit.systemPrompt,
      allowed,
      maxTurns: unit.maxTurns,
      mcpConfig: MCP_CONFIG,
      repoContext: unit.repoContext,
      prompt,
    });
    console.log(`\n[runtime] run ${sanitizeLog(unit.runId)}${contextIdOf(unit) ? ' continue=' + sanitizeLog(contextIdOf(unit)) : ''} thread=${sanitizeLog(unit.threadId ?? 'general')}`);
    console.log(`[runtime] tools agent=${sanitizeLog(unit.agent || unit.agentFile || '-')} declared=${declared.length} wiring=${(unit.allowedTools || '').split(',').filter(Boolean).length} mode=${sanitizeLog(unit.toolsMode || 'merge')} -> ${sanitizeLog(allowed.length ? allowed.join(',') : '(none)')}`);
    if (unit.systemPrompt) console.log(`[runtime] appending system prompt (${unit.systemPrompt.length} chars)`);
    resolve(spawnClaude(args, unit, Boolean(contextIdOf(unit)), allowed, signal));
  });
}

// spawnClaude runs one `claude` invocation.
//
// A RESUME whose session no longer exists is retried ONCE without --resume.
// Sessions live in $HOME/.claude/projects/-data-workspace/, so they vanish
// whenever /data/context does not outlive the pod — an install without a context PVC,
// an eviction, a node move. Losing the thread's context is a real cost; failing
// the reply outright is a worse one, and it fails with an EMPTY result because
// claude never reaches its result event, so the person who typed sees "failed"
// and no reason at all.
//
// Only a resume is retried, and only once: an ordinary agent failure must not be
// silently run twice, which would double the cost and could repeat a mutation.

// resumeSucceeded decides whether one attempted resume actually recovered
// the context — the vendor's own signal (a session id, any result text) or
// at minimum no explicit "not found" on stderr. Shared between the first
// attempt and the one retry, so each is judged by what it actually did,
// never by which attempt number it was.
function resumeSucceeded(out) {
  if (out.status === 'succeeded') return true;
  // A session that was found emits session_id early, even on a later
  // failure. No session id AND no result is what a missing session looks
  // like; the stderr text is the direct confirmation when the CLI gives one.
  const lost = !out.sessionId && !out.result;
  const saysSoOnStderr = /no conversation found|session .* not found|could not find session/i.test(out.stderr || '');
  return !lost && !saysSoOnStderr;
}

// storageOutageReport is the shared shape of a resume failure the manager
// must read as "no continuity", never as a quiet substitute for one — see
// `continuity: 'unavailable'` in docs/contracts/runtime.md.
function storageOutageReport(first, reason, resultText) {
  return strip({
    status: 'failed',
    exitCode: first.exitCode ?? 1,
    // The handle is still surrendered when the CLI produced one: continuing a
    // partial context beats starting over.
    sessionId: first.sessionId,
    continuity: 'unavailable',
    continuityReason: reason,
    result: resultText,
    stderr: first.stderr,
  });
}

async function spawnClaude(args, unit, isResume, allowed, signal = undefined) {
  const attempt = (argv) =>
    new Promise((resolve) => {
      const p = spawn(CLAUDE_BIN, argv, {
        cwd: startDirectory(),
        env: { ...process.env, RUN_ID: unit.runId, TG_THREAD_ID: unit.threadId != null ? String(unit.threadId) : '' },
        stdio: ['ignore', 'pipe', 'pipe'],
      });
      let buf = '', sessionId = null, result = '', brief = '', stderr = '';
      const calls = newCallRecorder();
      // Tool calls the model could not FORM. Nothing executes them, so a run
      // that only makes those looks busy and answers from whatever it already
      // had — see spin.js.
      const watch = newSpinWatch(SPIN_LIMIT);
      let spin = null, kill = null;
      // stop is the one way a run's process is ended early — a spin verdict
      // or the host's cancel. TERM first, KILL only if it does not go: an
      // outright kill is a last resort, and a CLI that ignores TERM must still
      // not be able to hold the pod.
      const stop = () => {
        if (kill) return;
        p.kill('SIGTERM');
        kill = setTimeout(() => p.kill('SIGKILL'), 5000);
      };
      const onCancel = () => stop();
      if (signal) {
        if (signal.aborted) onCancel();
        else signal.addEventListener('abort', onCancel, { once: true });
      }
      p.stdout.on('data', (c) => {
        buf += c;
        let nl;
        while ((nl = buf.indexOf('\n')) >= 0) {
          const line = buf.slice(0, nl);
          buf = buf.slice(nl + 1);
          if (!line.trim()) continue;
          let ev;
          try { ev = JSON.parse(line); } catch { console.log(line); continue; }
          if (ev.session_id && !sessionId) sessionId = ev.session_id;
          if (ev.type === 'result') {
            // Extracted BEFORE the host's byte cap on `result`: a brief
            // written late in a long answer must not be sliced away with the
            // rest.
            const extracted = extractBrief(ev.result || '');
            result = extracted.text;
            brief = extracted.brief;
          }
          if (ev.type === 'system' && ev.subtype === 'init') {
            // The vendor's own account of what it actually has — cross-check
            // it against what we asked it to grant, once, right here: it is
            // the only point in this process that ever sees it.
            logUngrantedTools(allowed, ev.tools, ev.mcp_servers, (m) => console.log(sanitizeLog(m)));
          }
          calls.note(ev);
          const txt = formatEvent(ev, line);
          if (txt) process.stdout.write(txt);
          if (ev.type === 'assistant' && !spin) {
            for (const b of ev.message?.content || []) {
              if (b.type !== 'tool_use') continue;
              const verdict = noteToolUse(watch, b.name, b.input);
              if (!verdict) continue;
              spin = verdict;
              console.log(
                `[runtime] ${verdict.name} called ${verdict.repeats}x with the same unparsable arguments — ` +
                  `nothing ran, ending the run: ${verdict.raw.slice(0, 160)}`,
              );
              stop();
              break;
            }
          }
        }
      });
      p.stderr.on('data', (c) => {
        stderr += c;
        process.stderr.write(c);
      });
      // The process never started (ENOENT, EACCES before exec) — no
      // exitCode, exactly like the prompt-read failures above: there is no
      // process exit to report.
      p.on('error', (e) => {
        if (kill) clearTimeout(kill);
        if (signal) signal.removeEventListener('abort', onCancel);
        resolve({ status: 'failed', sessionId, result: `spawn: ${e.message}`, stderr, ...calls.report() });
      });
      p.on('close', (code) => {
        if (kill) clearTimeout(kill);
        if (signal) signal.removeEventListener('abort', onCancel);
        if (spin) {
          // FAILED, and said plainly. The alternative is what happened before
          // this existed: a run reported success while every tool call in it
          // had been discarded unread.
          return resolve({ status: 'failed', exitCode: code ?? -1, sessionId, result: spinMessage(spin), stderr, ...calls.report(), ...(brief ? { brief } : {}) });
        }
        if (watch.total > 0) {
          // Recovered on its own, which is the common case — by ABANDONING the
          // tool and answering from what the session already held, twice out of
          // twice observed. The log line is for whoever operates this; the
          // notice on the answer is for whoever asked, because the answer does
          // not say it.
          console.log(`[runtime] ${watch.total} tool call(s) never ran — the arguments were not valid JSON`);
          const notice = discardedNotice(watch);
          if (notice && result) result = `${result}\n\n${notice}`;
        }
        resolve({ status: code === 0 ? 'succeeded' : 'failed', exitCode: code, sessionId, result, stderr, ...calls.report(), ...(brief ? { brief } : {}) });
      });
    });

  const first = await attempt(args);
  // A cancelled run is already decided by the host: no continuity ladder, and
  // never a second spawn.
  if (signal?.aborted) return strip(first);
  if (!isResume) return strip({ ...first, continuity: 'new' });
  if (resumeSucceeded(first)) return strip({ ...first, continuity: 'continued' });

  // GONE, NOT ANSWERING, or UNREADABLE? The three look identical from one
  // attempt and must not be treated alike: a shared filesystem can fail to
  // answer for seconds — a restarting share-manager, a stale handle after
  // this pod moved, a listing that has not yet seen a file another node
  // wrote — and ending a conversation over a lag of that kind would turn a
  // storage nicety into a correctness bug. An answer of "not there" is a
  // loss; the store itself erroring is an OUTAGE and must never be read as
  // either "not there" or "continued".
  const contextId = contextIdOf(unit);
  const presence = await checkContextPresence(contextId);

  if (presence === 'unavailable') {
    const reason =
      `the stored context for this conversation could not be read under ${SESSIONS_DIR} — the store ` +
      'itself errored rather than answering "not found" (a stale mount, a permission error, or a share ' +
      'manager that has not come back)';
    console.log(`[runtime] ${reason} — reporting an outage, not a loss`);
    return storageOutageReport(
      first,
      reason,
      '⚠️ **This conversation cannot be continued right now.**\n\n' +
        'Its stored context could not be read — that looks like a storage outage, not a lost conversation. ' +
        `Reason: ${reason}`,
    );
  }

  if (presence === 'present') {
    console.log('[runtime] context reappeared on re-check — the store was slow, not empty');
    const retried = await attempt(args);
    if (signal?.aborted) return strip(retried);
    if (resumeSucceeded(retried)) return strip({ ...retried, continuity: 'continued' });
    // The store answered present, yet the vendor still could not resume it —
    // report exactly what happened, with no continuity claim of a recovery
    // that did not occur. An absent `continuity` is a claim of nothing, never
    // a lost context (docs/contracts/runtime.md).
    return strip(retried);
  }

  // presence === 'missing': confirmed gone, not merely slow to answer.
  // DO NOT answer without it: a conversation without its context is not that
  // conversation, it is a new one wearing the same name and thread. Answering
  // anyway presents the second as the first to the person replying, and an
  // agent asked to undo something it has no memory of will guess. Fail, say
  // why, and spend no second invocation on an answer that should not exist.
  const reason =
    'the stored context for this conversation could not be reached — no session files under ' +
    `${SESSIONS_DIR} (is /data/context backed by a volume? without one it dies with the pod)`;
  console.log(`[runtime] ${reason} — failing rather than answering without it`);
  // NEVER an empty result. Failing with nothing to read is precisely why this
  // path used to answer without context instead, and reintroducing it as the
  // fix would be the same mistake wearing the opposite decision.
  return storageOutageReport(
    first,
    reason,
    '⚠️ **This conversation cannot be continued.**\n\n' +
      'Its stored context is no longer available, so answering now would mean answering with no ' +
      'memory of what came before — including anything already done. Start a new conversation to ' +
      `continue.\n\nReason: ${reason}`,
  );
}

/**
 * checkContextPresence re-checks after short delays, distinguishing three
 * outcomes that look identical from one failed resume attempt: the context
 * REAPPEARING (`'present'`, the store was merely slow), confirmed absence
 * after the full ladder (`'missing'`), and the store itself failing to
 * answer at all (`'unavailable'`) — an I/O error is NOT a "not found", and
 * reading it as one is exactly the conflation this exists to prevent.
 *
 * Bounded and short on purpose: a person is waiting on a chat reply, so the
 * budget is seconds. Long enough for a share-manager restart or an attribute
 * cache to settle; nowhere near long enough to read as a hung reply. An
 * unreadable store fails this check immediately instead of walking the rest
 * of the ladder — waiting out a fixed I/O error changes nothing about it.
 */
async function checkContextPresence(contextId) {
  if (!contextId) return 'missing';
  for (const waitMs of [500, 1500, 3000]) {
    await new Promise((r) => setTimeout(r, waitMs));
    try {
      if (await sessionFileExists(SESSIONS_DIR, contextId)) return 'present';
    } catch {
      return 'unavailable';
    }
  }
  return 'missing';
}

/**
 * sessionFileExists looks for a context's transcript anywhere under dir.
 *
 * A directory that simply does not exist (ENOENT) reads as "not found" —
 * legitimate when a context was never stored here. Any other error (EACCES,
 * EIO, ESTALE, a stale NFS handle) is NOT "not found" and is left to
 * propagate, so the caller can tell a store that answered "no" from one that
 * could not answer at all.
 */
async function sessionFileExists(dir, contextId) {
  let entries;
  try {
    entries = await fs.promises.readdir(dir, { withFileTypes: true });
  } catch (e) {
    if (e.code === 'ENOENT') return false;
    throw e;
  }
  for (const e of entries) {
    if (e.isDirectory()) {
      if (await sessionFileExists(`${dir}/${e.name}`, contextId)) return true;
    } else if (e.name.includes(contextId)) {
      return true;
    }
  }
  return false;
}

// SESSIONS_DIR is where this runtime keeps conversation context. It is
// claude-code's layout, and it is the ONLY component that knows it — the
// manager stores an opaque handle and assumes nothing about where it points.
const SESSIONS_DIR = `${process.env.HOME || '/data/context'}/.claude/projects`;

// contextIdOf reads the handle the manager sent. Prefers the current name and
// falls back to the retired one for one release, so this image works against a
// manager on either side of the rename.
function contextIdOf(unit) {
  return unit.runtimeContextId || unit.resumeSessionId || '';
}

/** strip removes the internal stderr capture from what is reported. */
function strip({ stderr, ...rest }) {
  return rest
}

// ---- the harness -----------------------------------------------------------------

// toReport turns runClaude's outcome into the completion report: the context
// handle goes out under BOTH names for one release — the current one, and the
// retired spelling so this image also works against an older manager. The host
// adds `runId` and trims the report to the published bounds.
function toReport(out) {
  const { sessionId, ...rest } = out;
  return { ...rest, ...(sessionId ? { runtimeContextId: sessionId, sessionId } : {}) };
}

// runUnit: a unit that throws (a bug, a malformed spawn) FAILS THAT RUN with a
// reason rather than take the whole pod process down — the next unit must
// still run. The workspace itself is no longer this process's concern:
// workspace-sync populates it before this pod ever starts.
async function runUnit(unit, signal = undefined) {
  try {
    return await runClaude(unit, signal);
  } catch (e) {
    console.error(`[runtime] run ${sanitizeLog(unit.runId)}: ${e.message}`);
    return { status: 'failed', result: `run failed: ${e.message}` };
  }
}

// createHarness is the whole vendor surface the runtime-host library sees.
// There is no session to keep between units: each unit spawns its own CLI,
// resuming from the context volume. ready() has nothing to restore — the
// durable context belongs to the context-sync sidecar — and the process holds
// nothing at shutdown.
function createHarness() {
  return {
    async ready() {},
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


// module.exports precedes the entry point so a test can `require()` this file
// for its pure/subprocess-driving pieces without the host ever starting —
// that only happens when this file is the process entry point.
module.exports = {
  formatEvent, runClaude, spawnClaude,
  checkContextPresence, sessionFileExists, contextIdOf, strip, extractBrief,
  createHarness, toReport, runUnit, loadHost,
  SESSIONS_DIR, CLAUDE_BIN, WORKSPACE, START_DIR, startDirectory,
};

if (require.main === module) {
  const host = loadHost().createHost({ harness: createHarness(), addr: process.env.RUN_API_ADDR });
  // javascript:S7785 wants top-level `await` here instead. Real top-level
  // await is an ESM feature and is a SyntaxError in a CommonJS module (this
  // file has no package.json, so CommonJS is Node's default) -- converting
  // this file and everything it requires to ESM is a far larger change than
  // this line justifies. NOSONAR rather than a real fix.
  host.listen().then(({ host: h, port }) => { // NOSONAR
    console.log(`[runtime] claude runtime — run API on ${h}:${port} workspace=${WORKSPACE} start=${startDirectory()}`);
  }).catch((e) => {
    console.error(`[runtime] could not serve the run API: ${e.message}`);
    process.exit(1);
  });
}
