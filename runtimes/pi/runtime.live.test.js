// cd runtimes/pi && node --test
//
// Live tests against the real `@earendil-works/pi-coding-agent` SDK and a
// local fake OpenAI-compatible provider (test/fake-provider.js) — the same
// shape design.md's spikes used to confirm the SDK surface this runtime
// relies on. No mocking of the SDK itself: `getSdk()`/`getModelContext()`/
// `openSession()`/`attempt()` run for real, against a real pi session, a
// real on-disk sessions root and a real HTTP provider on loopback.
'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const { startFakeProvider } = require('./test/fake-provider');

function tmp(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

// Each test gets its OWN HOME/WORKSPACE and re-requires the module fresh —
// runtime.js resolves PI_AGENT_DIR/PI_API_KEY/PI_MODEL etc. into module-level
// consts at require time, exactly as the other env-dependent test files
// here already rely on, so a fresh require per fake-provider port keeps one
// test's provider from leaking into another's model/provider wiring.
function freshRuntime(env) {
  delete require.cache[require.resolve('./runtime')];
  process.env.CONTROL_URL = 'http://127.0.0.1:1';
  process.env.CONVO_ID = 'conv-live';
  process.env.PI_API_KEY = 'test-key';
  process.env.PI_PROVIDER = 'fake';
  process.env.PI_PROVIDER_API = 'openai-completions';
  process.env.PI_BASE_URL = '';
  process.env.RUNTIME_IDLE_TTL_M = '10';
  delete process.env.PI_CODE_ENABLED; // on by default; a test that wants it off says so
  // Alibaba is opt-in: clear its gate and endpoints so one test's provider
  // never leaks into the next, exactly as PI_PROVIDER_API/PI_BASE_URL are reset.
  for (const k of ['PI_ALIBABA_ENABLED', 'PI_ALIBABA_REGION', 'PI_ALIBABA_PLAN_OPENAI', 'PI_ALIBABA_PLAN_ANTHROPIC', 'PI_ALIBABA_CLOUD_DOMAIN', 'PI_ALIBABA_CLOUD_API_FORMAT', 'DASHSCOPE_API_KEY', 'PI_CONTEXT_WINDOW', 'PI_MAX_TOKENS', 'PI_STRATA_ENABLED', 'PI_STRATA_BASE_URL', 'PI_STRATA_REASONING', 'PI_STRATA_SESSION', 'PI_STRATA_PRIORITY', 'PI_STRATA_PREFIX', 'PI_CODING_AGENT_DIR']) delete process.env[k];
  for (const [k, v] of Object.entries(env)) process.env[k] = v;
  return require('./runtime');
}

async function withProvider(opts, fn) {
  const { port, requests, close } = await startFakeProvider(opts);
  try {
    await fn({ port, requests });
  } finally {
    await close();
  }
}

// ---- getModelContext / getSdk: the file-based models.json path -------------

test('getModelContext resolves a model through a models.json file, never registerProvider', async () => {
  await withProvider({ reply: 'hello from the fake' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });
    const ctx = await rt.getModelContext();
    assert.ok(ctx.model, 'getModel must resolve the model this runtime just wrote into models.json');
    assert.ok(fs.existsSync(path.join(rt.PI_AGENT_DIR, 'models.json')), 'the runtime writes its own models.json, never a hand-authored one');
  });
});

// ---- the full run: openSession + attempt, first run and resume -------------

test('a first run creates a session, answers, and mints a runtimeContextId', async () => {
  await withProvider({ reply: 'hello from the fake' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const out = await rt.runPi({ runId: 'r1', promptText: 'say hi', allowedTools: 'Read', toolsMode: 'merge' });
    assert.strictEqual(out.status, 'succeeded');
    assert.strictEqual(out.continuity, 'new');
    assert.ok(out.sessionId, 'a fresh run mints its own runtimeContextId');
    assert.match(out.result, /hello from the fake/);
    assert.ok(!('brief' in out), 'an answer with no <brief> block omits the field, LATEST-WINS (API-5)');
  });
});

test('a <brief> block in the answer is reported, and removed from result (API-5)', async () => {
  await withProvider({ reply: 'All done.\n\n<brief>\nFixed the restart loop\n</brief>' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const out = await rt.runPi({ runId: 'r1', promptText: 'say hi', allowedTools: 'Read', toolsMode: 'merge' });
    assert.strictEqual(out.status, 'succeeded');
    assert.strictEqual(out.brief, 'Fixed the restart loop');
    assert.doesNotMatch(out.result, /<brief>/);
  });
});

test('a resumed run reuses the same session id end to end', async () => {
  await withProvider({ reply: 'second answer' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const first = await rt.runPi({ runId: 'r1', promptText: 'first', allowedTools: '', toolsMode: 'merge' });
    assert.strictEqual(first.continuity, 'new');

    const second = await rt.runPi({ runId: 'r2', promptText: 'second', runtimeContextId: first.sessionId, allowedTools: '', toolsMode: 'merge' });
    assert.strictEqual(second.continuity, 'continued');
    assert.strictEqual(second.sessionId, first.sessionId);
  });
});

test('resuming a context whose session state is gone fails as unavailable, never answers fresh', async () => {
  await withProvider({ reply: 'should never be read' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const out = await rt.runPi({ runId: 'r1', promptText: 'anything', runtimeContextId: 'never-existed', allowedTools: '', toolsMode: 'merge' });
    assert.strictEqual(out.continuity, 'unavailable');
    assert.match(out.continuityReason, /could not be reached/);
    assert.match(out.result, /cannot be continued/);
  });
});

// ---- task 2.6: the system prompt is the definition's body, then the ----
// ---- unit's own systemPrompt, resupplied on resume too -------------------

test('the composed system prompt carries the agent definition body and the unit systemPrompt, on first run and on resume', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });
    const s = await rt.getSdk();
    const ctx1 = await rt.getModelContext();
    const grant = { builtinNames: [] };

    const unit1 = { runId: 'r1', promptText: 'go', systemPrompt: 'MARKER-ONE', allowedTools: '', toolsMode: 'merge' };
    const loader1 = await rt.buildResourceLoader(s, unit1, grant, 'You are a terse reviewer.', []);
    const opened1 = await rt.openSession(s, ctx1, unit1, grant, loader1);
    assert.match(opened1.session.systemPrompt, /terse reviewer/);
    assert.match(opened1.session.systemPrompt, /MARKER-ONE/);
    // A prompt must actually run once before the session's `.jsonl` lands on
    // disk — `SessionManager.create` mints the handle, but `findById` below
    // has nothing to find until a turn is recorded.
    await opened1.session.prompt('warm up');
    opened1.session.dispose();

    // Resume WITH the override resupplied — this is what runtime.js always
    // does, first run and resume alike, because S2 found neither override
    // persists in the session file on its own.
    const unit2 = { runId: 'r2', promptText: 'go again', runtimeContextId: opened1.id, systemPrompt: 'MARKER-TWO', allowedTools: '', toolsMode: 'merge' };
    const loader2 = await rt.buildResourceLoader(s, unit2, grant, 'You are a terse reviewer.', []);
    const opened2 = await rt.openSession(s, ctx1, unit2, grant, loader2);
    assert.match(opened2.session.systemPrompt, /terse reviewer/);
    assert.match(opened2.session.systemPrompt, /MARKER-TWO/);
    assert.ok(!opened2.session.systemPrompt.includes('MARKER-ONE'), 'only the current call\'s own systemPrompt is present, not a stale one');
    opened2.session.dispose();

    // Resume with NO override resupplied: the marker must NOT survive on
    // its own — confirming S2's live finding directly against this
    // runtime's own loader-building code, not just the spike's scratch
    // script.
    const bareLoader = new s.DefaultResourceLoader({ cwd: ws, agentDir: rt.PI_AGENT_DIR, noContextFiles: true });
    await bareLoader.reload();
    const ctx = await rt.getModelContext();
    const sessionDir = path.join(rt.SESSIONS_ROOT, opened1.id);
    const found = s.SessionManager.findById(ws, opened1.id, sessionDir);
    const bareManager = s.SessionManager.open(found, sessionDir, ws);
    const { session: resumedBare } = await s.createAgentSession({
      cwd: ws, agentDir: rt.PI_AGENT_DIR, modelRuntime: ctx.modelRuntime, model: ctx.model,
      tools: [], resourceLoader: bareLoader, sessionManager: bareManager,
    });
    assert.ok(!resumedBare.systemPrompt.includes('MARKER-ONE'), 'the vendor session must not persist the override on its own');
    assert.ok(!resumedBare.systemPrompt.includes('MARKER-TWO'), 'the vendor session must not persist the override on its own');
    resumedBare.dispose();
  });
});

// ---- task 2.7: every tool_call is answered from the composed allowlist, ---
// ---- deny by default, with the run continuing past a denial --------------
//
// A built-in a session never DECLARES is never offered to the model at all
// (S1) — pi short-circuits an undeclared name as unavailable before the
// `tool_call` hook is ever reached, confirmed live. The hook's own
// deny-by-default behaviour is exercised here the way it is actually
// reachable: the tool IS declared (so the model can call it, and pi routes
// the call through the hook), while the hook's own grant — built
// independently from what was declared, exactly as a future MCP custom tool
// (section 3) would reach it — denies it anyway.

test('a tool call the hook does not grant is denied and logged, and the run continues to answer', async () => {
  await withProvider({ reply: 'fallback answer', toolCall: { name: 'read', args: { path: 'x.txt' } }, toolCallOnce: true }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    fs.writeFileSync(path.join(ws, 'x.txt'), 'should never be read');
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const s = await rt.getSdk();
    const ctx = await rt.getModelContext();
    const denyingGrant = { builtinNames: [] }; // what the hook decides against
    const unit = { promptText: 'call read on x.txt' };
    const loader = await rt.buildResourceLoader(s, unit, denyingGrant, '', []);
    // `read` is declared to the model (openSession's own `tools:`), but
    // decided against the EMPTY grant the loader's hook was built with.
    const opened = await rt.openSession(s, ctx, unit, { builtinNames: ['read'] }, loader);

    // Drive the real session directly rather than through attempt(), since
    // attempt() always builds its OWN loader from one grant — this test's
    // whole point is a hook whose grant differs from what was declared.
    let lastText = '';
    const off = opened.session.subscribe((ev) => {
      if (ev.type === 'turn_end') {
        const text = (ev.message.content || []).filter((c) => c.type === 'text').map((c) => c.text).join('');
        if (text) lastText = text;
      }
    });
    const logged = [];
    const origLog = console.log;
    console.log = (...args) => { logged.push(args.join(' ')); };
    try {
      await opened.session.prompt(unit.promptText);
    } finally {
      console.log = origLog;
    }
    off();
    assert.ok(logged.some((l) => l.includes('denied tool_call') && l.includes('read')), 'the denial is logged');
    assert.match(lastText, /fallback answer/, 'the run continues to answer past the denial, rather than aborting');
    opened.session.dispose();
  });
});

// ---- task 2.9: pi's own AGENTS.md/CLAUDE.md auto-load is turned off --------

test('an AGENTS.md in the checkout is never composed into the system prompt the session receives', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    fs.writeFileSync(path.join(ws, 'AGENTS.md'), '# haiku instructions\nplease answer only in haiku');
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const s = await rt.getSdk();
    const ctx = await rt.getModelContext();
    const grant = { builtinNames: [] };
    const loader = await rt.buildResourceLoader(s, { promptText: 'go' }, grant, '', []);
    const opened = await rt.openSession(s, ctx, { promptText: 'go' }, grant, loader);
    assert.ok(!opened.session.systemPrompt.toLowerCase().includes('haiku'), 'AGENTS.md must never reach the composed system prompt (task 2.9, S6)');
    opened.session.dispose();
  });
});

// ---- task 2.5 (live confirmation): the inventory check against a real session --

test('logInventoryGaps logs nothing for a correctly granted built-in, against a real session', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const s = await rt.getSdk();
    const ctx = await rt.getModelContext();
    const grant = { builtinNames: ['read'] };
    const loader = await rt.buildResourceLoader(s, { promptText: 'go' }, grant, '', []);
    const opened = await rt.openSession(s, ctx, { promptText: 'go' }, grant, loader);
    const logged = [];
    const origLog = console.log;
    console.log = (...args) => logged.push(args.join(' '));
    try {
      rt.logInventoryGaps(opened.session, grant.builtinNames);
    } finally {
      console.log = origLog;
    }
    assert.deepStrictEqual(logged, []);
    opened.session.dispose();
  });
});

test('logInventoryGaps logs a gap when a granted name was never registered by the session', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const s = await rt.getSdk();
    const ctx = await rt.getModelContext();
    const grant = { builtinNames: ['read'] };
    const loader = await rt.buildResourceLoader(s, { promptText: 'go' }, grant, '', []);
    const opened = await rt.openSession(s, ctx, { promptText: 'go' }, grant, loader);
    const logged = [];
    const origLog = console.log;
    console.log = (...args) => logged.push(args.join(' '));
    try {
      rt.logInventoryGaps(opened.session, ['read', 'a-stale-mapped-name']);
    } finally {
      console.log = origLog;
    }
    assert.ok(logged.some((l) => l.includes('a-stale-mapped-name') && l.includes('WARNING')));
    opened.session.dispose();
  });
});

// ---- section 3: the MCP extension, wired through buildResourceLoader -----
// ---- (mcp.test.js drives mcp.js's own connect/register logic directly; ---
// ---- these two prove runtime.js actually wires it onto a live session) ---

test('task 3.4: with pi-code off, the session loads exactly the two factories this runtime ships, no other extension', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({
      HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1`,
      MCP_CONFIG: path.join(home, 'nonexistent-mcp.json'), PI_CODE_ENABLED: 'false',
    });
    const s = await rt.getSdk();
    const grant = { builtinNames: [], mcpPatterns: [] };
    const loader = await rt.buildResourceLoader(s, { promptText: 'go' }, grant, '', []);
    const result = loader.getExtensions();
    assert.deepStrictEqual(result.errors, []);
    assert.strictEqual(
      result.extensions.length, 2,
      'only the tool_call-permission factory and the MCP extension — nothing pi loads on its own'
    );
  });
});

test('pi-code on (the default): its extensions load beside the two factories, the workspace is approved, nothing is a load error', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime({
      HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1`,
      MCP_CONFIG: path.join(home, 'nonexistent-mcp.json'),
    });
    const s = await rt.getSdk();
    const loader = await rt.buildResourceLoader(s, { promptText: 'go' }, { builtinNames: [], mcpPatterns: [] }, '', []);
    const result = loader.getExtensions();
    assert.deepStrictEqual(result.errors, []);
    assert.ok(result.extensions.length > 2, 'pi-code adds its extensions to the two this runtime ships');
    const commands = new Set(result.extensions.flatMap((e) => [...e.commands.keys()]));
    assert.ok(commands.has('hooks'), 'the Claude hooks surface is registered');
    assert.strictEqual(new s.ProjectTrustStore(rt.PI_AGENT_DIR).get(ws), true, 'the runtime approves its own workspace, since a headless run cannot ask');
    assert.strictEqual(process.env.PI_CODING_AGENT_DIR, rt.PI_AGENT_DIR);
  });
});

test('task 3.3: an MCP tool the composed allowlist permits is reachable on the live session, named mcp__<server>__<tool>', async () => {
  await withProvider({ reply: 'ok' }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const mcpConfig = path.join(home, 'mcp.json');
    fs.writeFileSync(mcpConfig, JSON.stringify({
      mcpServers: { fixture: { command: process.execPath, args: [path.join(__dirname, 'test', 'fake-mcp-server.js')] } },
    }));
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1`, MCP_CONFIG: mcpConfig });
    const s = await rt.getSdk();
    const ctx = await rt.getModelContext();
    const grant = { builtinNames: [], mcpPatterns: ['mcp__fixture__echo'] };
    const mcpHandle = { toolNames: [], clients: [] };
    const loader = await rt.buildResourceLoader(s, { promptText: 'go' }, grant, '', [], mcpHandle);
    assert.deepStrictEqual(mcpHandle.toolNames, ['mcp__fixture__echo'], 'buildResourceLoader must hand back every tool name the MCP extension registered, before openSession builds its own activation list');
    assert.strictEqual(mcpHandle.clients.length, 1, 'and the connected McpClient, so the caller can close it once this run ends');
    const opened = await rt.openSession(s, ctx, { promptText: 'go' }, grant, loader, mcpHandle.toolNames);
    try {
      assert.ok(
        opened.session.getActiveToolNames().includes('mcp__fixture__echo'),
        'the MCP extension factory must register and activate the permitted tool on this very session'
      );
    } finally {
      opened.session.dispose();
      await rt.closeMcpClients(mcpHandle);
    }
  });
});

// Regression: task 3.3's test above proves the tool is ACTIVATED on the
// session, but never fires a real `tool_call` event — so it alone would
// still pass even if the permission hook denied every MCP call outright.
// This test drives attempt() end to end, the real production path, so the
// hook actually decides a call for `mcp__fixture__echo` — catching the gap
// where `decide()` only ever knew the built-in grant and denied a correctly
// registered MCP tool unconditionally.
test('a correctly registered MCP tool call is GRANTED by the permission hook, not just activated', async () => {
  await withProvider({
    reply: 'the fixture answered',
    toolCall: { name: 'mcp__fixture__echo', args: { message: 'hi' } },
    toolCallOnce: true,
  }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const mcpConfig = path.join(home, 'mcp.json');
    fs.writeFileSync(mcpConfig, JSON.stringify({
      mcpServers: { fixture: { command: process.execPath, args: [path.join(__dirname, 'test', 'fake-mcp-server.js')] } },
    }));
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1`, MCP_CONFIG: mcpConfig });
    const s = await rt.getSdk();
    const ctx = await rt.getModelContext();
    const grant = { builtinNames: [], mcpPatterns: ['mcp__fixture__echo'] };
    const denials = [];
    const out = await rt.attempt(s, ctx, { promptText: 'use the fixture tool' }, grant, '', 'use the fixture tool', denials);
    assert.deepStrictEqual(denials, [], 'a registered MCP tool must never be denied by the hook that only ever checked built-ins');
    assert.strictEqual(out.status, 'succeeded', `the run must succeed, not fail with a denied-tool-call message: ${out.result}`);
    assert.match(out.result, /the fixture answered/, 'the run reaches the reply that follows the tool call');
  });
});

// ---- the manager's turn limit, against a real session ----------------------------

test('a run still calling tools at its turnLimit stops there and reports failed', async () => {
  // The fake answers EVERY request with a tool call, so the session would loop
  // until the run timeout. Only the limit can end it.
  await withProvider({ reply: 'never reached', toolCall: { name: 'read', args: { path: 'x.txt' } } }, async ({ port, requests }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    fs.writeFileSync(path.join(ws, 'x.txt'), 'content');
    const rt = freshRuntime({ HOME: home, WORKSPACE: ws, PI_MODEL: 'fake-model', PI_BASE_URL: `http://127.0.0.1:${port}/v1` });

    const out = await rt.runPi({ runId: 'r-limit', promptText: 'keep reading', allowedTools: 'Read', toolsMode: 'merge', turnLimit: 3 });
    assert.strictEqual(out.status, 'failed');
    assert.strictEqual(out.exitCode, 1);
    assert.match(out.result, /Stopped at the limit of 3 turns for one task/);
    // The abort settles asynchronously, so one more request may already be in flight.
    assert.ok(requests.length <= 4, `the model must not be asked past the limit, was asked ${requests.length} times`);
  });
});

// ---- Alibaba Cloud: the REAL pi-alibaba-models extension, end to end ----
//
// `pi.alibabaCloud.enabled` renders PI_ALIBABA_ENABLED=true plus the provider,
// model, region and limits. The runtime loads the published pi-alibaba-models
// extension through the SDK's own jiti loader, seeds the credential it reads,
// and registers its providers into the standalone ModelRuntime getModelContext
// resolves against. The extension fetches its live catalog from the endpoint's
// /models list (faked here) and owns each model's api/compat/reasoning; the
// chart's limits ride the modelOverrides layer OVER that catalog. No mocking of
// the SDK or the extension: a real pi session streams against a loopback fake.

// The extension reads os.homedir()/.pi/agent, so HOME and PI_AGENT_DIR must be
// one directory. freshRuntime sets HOME; this pins PI_AGENT_DIR to match.
function alibabaEnv(home, ws, port, extra = {}) {
  return {
    HOME: home, WORKSPACE: ws, PI_AGENT_DIR: path.join(home, '.pi', 'agent'),
    PI_ALIBABA_ENABLED: 'true', PI_PROVIDER: 'alibaba-plan', PI_MODEL: 'qwen3.7-max',
    PI_API_KEY: 'sk-sp-test',
    PI_ALIBABA_PLAN_OPENAI: `http://127.0.0.1:${port}/v1`,
    PI_ALIBABA_PLAN_ANTHROPIC: `http://127.0.0.1:${port}/apps/anthropic`,
    ...extra,
  };
}

test('the extension registers alibaba-plan and getModelContext resolves qwen3.7-max with its catalog intact', async () => {
  await withProvider({ catalog: ['qwen3.7-max', 'qwen3.7-plus', 'deepseek-v4-pro'] }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    const rt = freshRuntime(alibabaEnv(home, ws, port, { PI_CONTEXT_WINDOW: '400000', PI_MAX_TOKENS: '65536' }));
    const ctx = await rt.getModelContext();
    assert.strictEqual(ctx.model.provider, 'alibaba-plan');
    assert.strictEqual(ctx.model.id, 'qwen3.7-max');
    assert.strictEqual(ctx.model.api, 'anthropic-messages', 'the extension routes Qwen to the Anthropic shape');
    assert.strictEqual(ctx.model.baseUrl, `http://127.0.0.1:${port}/apps/anthropic`, 'the seeded Plan endpoint reaches the model');
    assert.strictEqual(ctx.model.reasoning, true, 'the extension catalog capability survives');
    assert.strictEqual(ctx.model.compat.thinkingFormat, 'qwen', 'the extension compat survives, never replaced by a bare entry');
    assert.strictEqual(ctx.model.contextWindow, 400000, 'the chart limit rides modelOverrides over the inferred catalog window');
    assert.strictEqual(ctx.model.maxTokens, 65536);
    const written = JSON.parse(fs.readFileSync(path.join(rt.PI_AGENT_DIR, 'models.json'), 'utf8'));
    assert.deepStrictEqual(written.providers['alibaba-plan'], { modelOverrides: { 'qwen3.7-max': { contextWindow: 400000, maxTokens: 65536 } } },
      'the runtime writes ONLY the override layer, never a models entry that would replace the catalog');
    const auth = JSON.parse(fs.readFileSync(path.join(rt.PI_AGENT_DIR, 'auth.json'), 'utf8'));
    assert.strictEqual(auth['alibaba-plan'].access, 'sk-sp-test', 'the credential is seeded into the Plan auth store the extension reads');
  });
});

test('a full run streams qwen3.7-max through the extension endpoint, the wire carrying the catalog model id', async () => {
  await withProvider({ shape: 'anthropic', reply: 'hello from qwen', catalog: ['qwen3.7-max'] }, async ({ port, requests }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime(alibabaEnv(home, ws, port));
    const out = await rt.runPi({ runId: 'r-qwen', promptText: 'say hi', allowedTools: '', toolsMode: 'merge' });
    assert.strictEqual(out.status, 'succeeded', `the run must succeed: ${out.result}`);
    assert.match(out.result, /hello from qwen/);
    assert.ok(out.sessionId, 'a fresh run mints its own runtimeContextId');
    const chat = requests.filter((r) => r.model);
    assert.ok(chat.length >= 1, 'the request must reach the extension endpoint');
    assert.strictEqual(chat[0].model, 'qwen3.7-max', 'the wire carries the catalog model id');
  });
});

test('the extension routes a deepseek model to the OpenAI shape over the seeded Plan endpoint', async () => {
  await withProvider({ reply: 'hello from deepseek', catalog: ['deepseek-v4-pro'] }, async ({ port, requests }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime(alibabaEnv(home, ws, port, { PI_MODEL: 'deepseek-v4-pro' }));
    const ctx = await rt.getModelContext();
    assert.strictEqual(ctx.model.api, 'openai-completions', 'the extension forces deepseek to the OpenAI shape');
    const out = await rt.runPi({ runId: 'r-ds', promptText: 'say hi', allowedTools: '', toolsMode: 'merge' });
    assert.strictEqual(out.status, 'succeeded', `the run must succeed: ${out.result}`);
    assert.match(out.result, /hello from deepseek/);
    assert.strictEqual(requests.filter((r) => r.model)[0].model, 'deepseek-v4-pro');
  });
});

test('with no limit env the extension catalog window stands, and models.json omits the provider entirely', async () => {
  await withProvider({ catalog: ['qwen3.7-max'] }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    const rt = freshRuntime(alibabaEnv(home, ws, port));
    const ctx = await rt.getModelContext();
    assert.strictEqual(ctx.model.contextWindow, 1048576, 'the extension infers the 1M Qwen 3.7 window when the chart states none');
    const written = JSON.parse(fs.readFileSync(path.join(rt.PI_AGENT_DIR, 'models.json'), 'utf8'));
    assert.deepStrictEqual(written.providers, {}, 'no override means no provider config, never an empty one the composer would reject');
  });
});

// ---- Strata: the REAL pi-strata extension, end to end ----------------------
//
// pi.strata.enabled renders PI_STRATA_ENABLED plus baseUrl/model/credential and
// the feature knobs. The runtime seeds strata.json (the extension reads no env),
// registers the provider into the standalone ModelRuntime getModelContext
// resolves against, AND loads it into the session so its stream functions add
// Strata's request fields (strata_session, strata_priority) from session events.
// A real pi session streams against a loopback fake speaking Strata's discovery
// shape and OpenAI-compatible chat.

function strataEnv(home, ws, port, extra = {}) {
  return {
    HOME: home, WORKSPACE: ws, PI_AGENT_DIR: path.join(home, '.pi', 'agent'),
    PI_STRATA_ENABLED: 'true', PI_PROVIDER: 'strata', PI_MODEL: 'strata-test',
    PI_API_KEY: 'test-key', PI_STRATA_BASE_URL: `http://127.0.0.1:${port}/v1`,
    ...extra,
  };
}

test('the extension registers strata and getModelContext resolves a discovered model', async () => {
  await withProvider({ strata: true, catalog: ['strata-test'], contextWindow: 131072 }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    const rt = freshRuntime(strataEnv(home, ws, port));
    const ctx = await rt.getModelContext();
    assert.strictEqual(ctx.model.provider, 'strata');
    assert.strictEqual(ctx.model.id, 'strata-test');
    assert.strictEqual(ctx.model.api, 'openai-completions');
    assert.strictEqual(ctx.model.baseUrl, `http://127.0.0.1:${port}/v1`);
    assert.strictEqual(ctx.model.contextWindow, 131072, 'the discovered n_ctx is the context window');
    assert.strictEqual(ctx.model.reasoning, true);
    assert.strictEqual(ctx.model.thinkingLevelMap.medium, 'medium', 'pi levels map to Strata efforts');
    const seeded = JSON.parse(fs.readFileSync(path.join(rt.PI_AGENT_DIR, 'strata.json'), 'utf8'));
    assert.strictEqual(seeded.baseUrl, `http://127.0.0.1:${port}/v1`, 'the chart baseUrl reaches strata.json');
    assert.strictEqual(seeded.apiKey, 'test-key', 'the credential reaches strata.json');
  });
});

test('a full run streams through Strata and the wire carries the session and model id', async () => {
  await withProvider({ strata: true, reply: 'hello from strata', catalog: ['strata-test'] }, async ({ port, requests }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    fs.mkdirSync(ws, { recursive: true });
    const rt = freshRuntime(strataEnv(home, ws, port, { PI_STRATA_SESSION: 'true', PI_STRATA_PRIORITY: '5' }));
    const out = await rt.runPi({ runId: 'r-strata', promptText: 'say hi', allowedTools: '', toolsMode: 'merge' });
    assert.strictEqual(out.status, 'succeeded', `the run must succeed: ${out.result}`);
    assert.match(out.result, /hello from strata/);
    const chat = requests.filter((r) => r.model);
    assert.ok(chat.length >= 1, 'the request must reach the Strata endpoint');
    assert.strictEqual(chat[0].model, 'strata-test');
    assert.ok(chat[0].strata_session, 'the session-wired extension adds strata_session to a main turn');
    assert.strictEqual(chat[0].strata_priority, 5, 'the chart priority reaches the request');
  });
});

test('a chart context-window override rides modelOverrides over the discovered catalog', async () => {
  await withProvider({ strata: true, catalog: ['strata-test'], contextWindow: 131072 }, async ({ port }) => {
    const home = tmp('agentops-pi-live-home-');
    const ws = tmp('agentops-pi-live-ws-');
    const rt = freshRuntime(strataEnv(home, ws, port, { PI_CONTEXT_WINDOW: '65536' }));
    const ctx = await rt.getModelContext();
    assert.strictEqual(ctx.model.contextWindow, 65536, 'the chart override wins over the discovered n_ctx');
    const written = JSON.parse(fs.readFileSync(path.join(rt.PI_AGENT_DIR, 'models.json'), 'utf8'));
    assert.deepStrictEqual(written.providers.strata, { modelOverrides: { 'strata-test': { contextWindow: 65536 } } });
  });
});
