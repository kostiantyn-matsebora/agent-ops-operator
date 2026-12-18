'use strict';

// TEST HARNESS. NOT A RUNTIME. A harness on the Node runtime-host library
// (runtimes/host/node) that plays the same scripted directives as
// test/stubruntime does on the Go one, so the run API conformance suite
// (../runapi_test.go) can hold both libraries to one set of checks. It is
// never built into an image.
//
// The directive is the first word of unit.promptVars.USER_TASK:
//
//   echo <text>      succeed, result "[stub] <text>"
//   hold <seconds>   keep the run open that long, ending early on a cancel
//   harness-error    the harness itself fails
//   ignore-cancel    hold the run and ignore a cancel
//   big-report       succeed with a report over the published bounds
//   stall            hold until cancelled
//
// STUB_READY_DELAY and STUB_CANCEL_SETTLE, each "<n>ms" or "<n>s", hold
// readiness back and replace the library's cancel settle.

const { createHost } = require('../../../../../runtimes/host/node');

function duration(name) {
  const raw = process.env[name];
  if (!raw) return 0;
  const m = /^(\d+)(ms|s)$/.exec(raw);
  if (!m) throw new Error(`${name} ${JSON.stringify(raw)} is not <n>ms or <n>s`);
  return Number(m[1]) * (m[2] === 's' ? 1000 : 1);
}

const readyAt = Date.now() + duration('STUB_READY_DELAY');
const settleMs = duration('STUB_CANCEL_SETTLE');

function sleep(ms, signal) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(resolve, ms);
    signal.addEventListener('abort', () => { clearTimeout(timer); reject(new Error('cancelled')); }, { once: true });
  });
}

const harness = {
  async ready() {
    const wait = readyAt - Date.now();
    if (wait > 0) await new Promise((r) => setTimeout(r, wait));
  },
  async execute(unit, { signal }) {
    const task = String((unit.promptVars && unit.promptVars.USER_TASK) || '');
    const [word, ...rest] = task.split(' ');
    console.log(`[stub] run ${unit.runId} directive=${word}`);
    switch (word) {
      case 'hold':
        await sleep((Number(rest[0]) || 30) * 1000, signal);
        return { status: 'succeeded', result: '[stub] held' };
      case 'stall':
        await sleep(3600 * 1000, signal);
        return { status: 'succeeded' };
      case 'harness-error':
        throw new Error('scripted harness error');
      case 'ignore-cancel':
        return new Promise(() => {}); // never settles: only the library's exit ends it
      case 'big-report':
        return { status: 'succeeded', result: 'x'.repeat(5000), turns: Array.from({ length: 250 }, () => ({ model: 'stub-model' })) };
      default:
        return { status: 'succeeded', result: `[stub] ${rest.join(' ')}`, runtimeContextId: 'stub-ctx', continuity: 'new' };
    }
  },
};

createHost({ harness, ...(settleMs ? { cancelSettleMs: settleMs } : {}) })
  .listen()
  .then(({ host, port }) => console.log(`[stub] run API on ${host}:${port}`))
  .catch((e) => { console.error(`[stub] ${e.message}`); process.exit(1); });
