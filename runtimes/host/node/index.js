'use strict';

// runtime-host: the run API every runtime container serves, on loopback,
// for a vendor harness to sit behind (openspec runtime-host, design D12).
//
//   POST /run                 {runId, unit}  202 + Location + Retry-After
//   GET  /run/{runId}         running | completed | failed (+ report)
//   POST /run/{runId}/cancel  202; a harness that ignores it ends the process
//   GET  /ready               200 once harness.ready() resolved, else 503
//   POST /shutdown            200, stops the harness, exits 0
//
// The harness is in-process and small:
//
//   { ready(): Promise<void>,
//     execute(unit, { signal }): Promise<report>,   // one unit at a time
//     shutdown?(): Promise<void> }
//
// A harness polls nothing, heartbeats nothing, times nothing out and speaks
// no manager protocol: the input-consumer container owns all of that. This
// file is a local library, never published, so it depends on node core only.

const http = require('node:http');
const { trimReport } = require('./trim');

const DEFAULT_ADDR = '127.0.0.1:8090';
const DEFAULT_RETRY_AFTER_S = 2;
// How long a harness gets to settle the call it was already told to stop
// before the process exits. Not a drain period: the run already reads
// `cancelled`, and nothing waits on this but the exit decision. One value for
// every implementation of the library: the conformance suite
// (platform/manager/test/conformance/runapi_test.go) holds the Node and Go
// hosts to it. `cancelSettleMs` overrides it for a test harness only — no
// shipped runtime passes it, and the cancel call itself carries no such
// value.
const DEFAULT_CANCEL_SETTLE_MS = 5000;
// How long a request body may take to finish arriving before the handler
// gives up on it. Guards against a stalled caller hanging a handler
// forever — the loopback caller is a trusted sibling container, not a
// hostile one, so this is a liveness floor, not a security boundary.
const DEFAULT_READ_BODY_TIMEOUT_MS = 10000;
const MAX_BODY_BYTES = 8 * 1024 * 1024;
const LOOPBACK_HOSTS = new Set(['127.0.0.1', 'localhost', '::1']);

const STATE = Object.freeze({ running: 'running', completed: 'completed', failed: 'failed' });
const REASON = Object.freeze({ cancelled: 'cancelled', harnessError: 'harness-error' });

/** parseAddr splits `host:port`, refusing anything that is not loopback. */
function parseAddr(addr) {
  const m = /^(\[[^\]]+\]|[^:]*):(\d+)$/.exec(String(addr || ''));
  if (!m) throw new Error(`run API address ${JSON.stringify(addr)} is not host:port`);
  const host = (m[1] || '127.0.0.1').replace(/^\[|\]$/g, '');
  const port = Number.parseInt(m[2], 10);
  if (port > 65535) throw new Error(`run API address ${JSON.stringify(addr)} has an invalid port`);
  if (!LOOPBACK_HOSTS.has(host)) {
    throw new Error(`run API address ${JSON.stringify(addr)} is not loopback: the run API is served on loopback only`);
  }
  return { host, port };
}

class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

function readJson(req, timeoutMs) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    let isOver = false;
    const timer = setTimeout(() => {
      // Same drain-without-destroy reasoning as the 413 path below: the
      // connection can still answer cleanly even though its body stalled.
      isOver = true;
      chunks.length = 0;
      reject(new HttpError(408, 'request body timed out'));
    }, timeoutMs);
    req.on('data', (c) => {
      // Past the limit the rest is read and dropped, never buffered: the 413
      // is answered with Connection: close, so the socket ends once it is out
      // (destroying it here would cut the answer off).
      if (isOver) return;
      size += c.length;
      if (size > MAX_BODY_BYTES) {
        isOver = true;
        chunks.length = 0;
        clearTimeout(timer);
        reject(new HttpError(413, `request body over ${MAX_BODY_BYTES} bytes`));
        return;
      }
      chunks.push(c);
    });
    req.on('error', (e) => { clearTimeout(timer); reject(e); });
    req.on('end', () => {
      clearTimeout(timer);
      try {
        const v = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        if (v === null || typeof v !== 'object' || Array.isArray(v)) throw new Error('body is not a JSON object');
        resolve(v);
      } catch (e) {
        reject(new HttpError(400, `malformed JSON body: ${e.message}`));
      }
    });
  });
}

function send(res, status, body, headers = {}) {
  const payload = JSON.stringify(body);
  res.writeHead(status, { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(payload), ...headers });
  res.end(payload);
}

/**
 * createHost builds the run API server around a harness.
 *
 * @param {object} opts
 * @param {object} opts.harness  { ready, execute, shutdown? }
 * @param {string} [opts.addr]   host:port, loopback only. Default RUN_API_ADDR, then 127.0.0.1:8090.
 * @param {Function} [opts.exit] process exit, injectable for tests
 * @param {Function} [opts.log]  one-line logger
 * @param {number} [opts.retryAfterSeconds]
 * @param {number} [opts.cancelSettleMs] test harnesses only; a shipped runtime never passes it
 * @param {number} [opts.readBodyTimeoutMs] test harnesses only; a shipped runtime never passes it
 */
function createHost(opts) {
  const { harness } = opts || {};
  if (!harness || typeof harness.ready !== 'function' || typeof harness.execute !== 'function') {
    throw new Error('createHost: harness must provide ready() and execute(unit, { signal })');
  }
  const { host, port } = parseAddr(opts.addr || process.env.RUN_API_ADDR || DEFAULT_ADDR);
  const exit = opts.exit || ((code) => process.exit(code));
  const log = opts.log || ((m) => console.log(`[runtime-host] ${m}`));
  const retryAfter = String(opts.retryAfterSeconds ?? DEFAULT_RETRY_AFTER_S);
  const cancelSettleMs = opts.cancelSettleMs ?? DEFAULT_CANCEL_SETTLE_MS;
  const readBodyTimeoutMs = opts.readBodyTimeoutMs ?? DEFAULT_READ_BODY_TIMEOUT_MS;

  let isReady = false;
  // The latest run only: its terminal state is kept until the next POST /run.
  let current = null;

  const locationOf = (runId) => `/run/${encodeURIComponent(runId)}`;

  function statusOf(run) {
    const body = { runId: run.runId, state: run.state };
    if (run.reason) body.reason = run.reason;
    if (run.detail) body.detail = run.detail;
    if (run.report) body.report = run.report;
    return body;
  }

  function settle(run, outcome) {
    run.settled = true;
    // A cancel already decided the status; the harness's late answer is dropped.
    if (run.state !== STATE.running) return;
    const { ok, value, error } = outcome;
    if (ok && value !== null && typeof value === 'object' && !Array.isArray(value)) {
      run.state = STATE.completed;
      run.report = trimReport({ ...value, runId: run.runId });
      return;
    }
    run.state = STATE.failed;
    run.reason = REASON.harnessError;
    run.detail = ok ? 'harness returned no report object' : String(error && error.message ? error.message : error);
    log(`run ${run.runId} failed: ${run.detail}`);
  }

  function startRun(runId, unit) {
    const controller = new AbortController();
    const run = { runId, state: STATE.running, controller, settled: false };
    run.finished = (async () => {
      try {
        return { ok: true, value: await harness.execute(unit, { signal: controller.signal }) };
      } catch (error) {
        return { ok: false, error };
      }
    })().then((outcome) => settle(run, outcome));
    return run;
  }

  async function postRun(req, res) {
    const body = await readJson(req, readBodyTimeoutMs);
    if (typeof body.runId !== 'string' || !body.runId) throw new HttpError(400, 'runId is required');
    if (body.unit === null || typeof body.unit !== 'object' || Array.isArray(body.unit)) {
      throw new HttpError(400, 'unit must be a JSON object');
    }
    const headers = { Location: locationOf(body.runId), 'Retry-After': retryAfter };
    if (current && current.runId === body.runId) {
      return send(res, 202, { runId: body.runId, state: current.state }, headers);
    }
    // One unit at a time: a cancelled run whose harness has not yet stopped still holds it.
    if (current && !current.settled) {
      return send(res, 409, { error: 'busy', runId: current.runId });
    }
    if (!isReady) return send(res, 503, { error: 'not ready: the harness context is not usable yet' });
    current = startRun(body.runId, body.unit);
    return send(res, 202, { runId: body.runId, state: STATE.running }, headers);
  }

  function getRun(res, runId) {
    if (!current || current.runId !== runId) return send(res, 404, { error: 'unknown run', runId });
    const headers = current.state === STATE.running ? { 'Retry-After': retryAfter } : {};
    return send(res, 200, statusOf(current), headers);
  }

  function cancelRun(res, runId) {
    if (!current || current.runId !== runId) return send(res, 404, { error: 'unknown run', runId });
    const run = current;
    if (run.state !== STATE.running) return send(res, 200, statusOf(run));
    run.state = STATE.failed;
    run.reason = REASON.cancelled;
    run.controller.abort();
    send(res, 202, statusOf(run));
    // Started independent of the write above: a client that disconnects
    // mid-response must not be what decides whether an unresponsive harness
    // ever costs the process.
    return exitUnlessSettled(run);
  }

  // The cancel is answered first; only then does a harness that never stopped cost the process.
  async function exitUnlessSettled(run) {
    let timer;
    const timeout = new Promise((resolve) => { timer = setTimeout(() => resolve('timeout'), cancelSettleMs); });
    const winner = await Promise.race([run.finished.then(() => 'settled'), timeout]);
    clearTimeout(timer);
    if (winner === 'timeout') {
      log(`run ${run.runId} did not stop on cancel — exiting the process`);
      exit(1);
    }
  }

  function shutdown(res) {
    send(res, 200, { ok: true });
    // Started independent of the write above, same reasoning as cancelRun.
    return teardown();
  }

  async function teardown() {
    if (current && current.state === STATE.running) current.controller.abort();
    try {
      if (typeof harness.shutdown === 'function') await harness.shutdown();
    } catch (e) {
      log(`harness shutdown failed: ${e.message}`);
    }
    exit(0);
  }

  const RUN_PATH = /^\/run\/([^/]+)(\/cancel)?$/;

  async function route(req, res) {
    const url = new URL(req.url, 'http://loopback');
    const p = url.pathname;
    const method = req.method;
    if (p === '/run') return method === 'POST' ? postRun(req, res) : methodNotAllowed(res, 'POST');
    if (p === '/ready') {
      if (method !== 'GET') return methodNotAllowed(res, 'GET');
      return isReady ? send(res, 200, { ready: true }) : send(res, 503, { ready: false });
    }
    if (p === '/shutdown') return method === 'POST' ? shutdown(res) : methodNotAllowed(res, 'POST');
    const m = RUN_PATH.exec(p);
    if (!m) throw new HttpError(404, 'not found');
    let runId;
    try { runId = decodeURIComponent(m[1]); } catch { throw new HttpError(400, 'malformed run id'); }
    if (m[2]) return method === 'POST' ? cancelRun(res, runId) : methodNotAllowed(res, 'POST');
    return method === 'GET' ? getRun(res, runId) : methodNotAllowed(res, 'GET');
  }

  function methodNotAllowed(res, allow) {
    return send(res, 405, { error: 'method not allowed' }, { Allow: allow });
  }

  const server = http.createServer((req, res) => {
    route(req, res).catch((e) => {
      if (res.headersSent) return;
      if (e instanceof HttpError) {
        return send(res, e.status, { error: e.message }, e.status === 413 || e.status === 408 ? { Connection: 'close' } : {});
      }
      log(`internal error: ${e.message}`);
      return send(res, 500, { error: 'internal error' });
    });
  });

  return {
    server,
    /** ready resolves once the harness reports its context usable. */
    ready: null,
    /** listen binds the loopback address and starts waiting on the harness. */
    async listen() {
      await new Promise((resolve, reject) => {
        server.once('error', reject);
        server.listen(port, host, resolve);
      });
      this.ready = Promise.resolve()
        .then(() => harness.ready())
        .then(() => { isReady = true; });
      // A harness that cannot become ready is a container that cannot serve: exit and let the pod restart.
      this.ready.catch((e) => {
        log(`harness not ready: ${e && e.message ? e.message : e}`);
        exit(1);
      });
      const addr = server.address();
      return { host, port: addr.port };
    },
    close() {
      return new Promise((resolve) => {
        server.closeAllConnections();
        server.close(() => resolve());
      });
    },
  };
}

module.exports = { createHost, parseAddr, DEFAULT_ADDR, DEFAULT_CANCEL_SETTLE_MS, STATE, REASON };
