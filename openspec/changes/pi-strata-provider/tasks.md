## 1. Runtime implementation — backend-developer

- [x] 1.1 Add `pi-strata` (exact pin 0.3.0) to `runtimes/pi/package.json`. Verify: `npm install` succeeds and the package's `pi` manifest is present.
- [x] 1.2 Write `runtimes/pi/strata.js`: the `PI_STRATA_ENABLED` gate, package-dir resolution, `strata.json` seeding from `PI_STRATA_BASE_URL`/`PI_API_KEY`/`PI_MAX_TOKENS`/`PI_STRATA_REASONING`/`PI_STRATA_SESSION`/`PI_STRATA_PRIORITY`/`PI_STRATA_PREFIX`, native provider registration into a `ModelRuntime`, and the session loader options. The extension reads `strata.json`, never env. Verify: `strata.test.js` passes.
- [x] 1.3 Branch `runtime.js`'s `getModelContext` on the gate: seed `strata.json`, write only the `modelOverrides` layer, register the extension's provider into the standalone runtime, resolve the model. Verify: the live test resolves a discovered model.
- [x] 1.4 Load the extension into `buildResourceLoader` (merged with pi-code's extension paths) so the session's `ExtensionRunner` re-registers the provider session-wired and its stream adds `strata_session`/`strata_priority`. Verify: the live run's request carries both fields.
- [x] 1.5 Copy `strata.js` in `runtimes/pi/Dockerfile`. The extension is always installed and gated by env, so no build arg is needed. Verify: the file list includes it.

## 2. Chart implementation — deployment-engineer

- [x] 2.1 Add the `strata` section to `chart/charts/pi/values.yaml`: `enabled` (false), `model`, `baseUrl`, `contextWindow`, `maxOutputTokens`, `reasoning`, `session`, `priority`, `prefix`, `credentialsSecret`. Verify: the default render produces no Strata env.
- [x] 2.2 Render `PI_STRATA_*` env in `agentops.piRuntimeEntry` (`chart/templates/_helpers.tpl`) and the active credential Secret in `runtime.yaml`, only when `strata.enabled`. The provider id is fixed `strata`. The `default` copy carries the same env. Verify: the enabled render includes the env and Secret.
- [x] 2.3 Fail the render when `strata.enabled` but `baseUrl` or `model` is missing, and when both `strata` and `alibabaCloud` are enabled. Verify: `helm template` fails naming the key.
- [x] 2.4 Add inline comments to `values.yaml` explaining each Strata key. Verify: the comments match the runtime's env names.
- [x] 2.5 Add the `pi-strata` permutation to `.github/workflows/ci.yml`. Verify: it renders and validates.

## 3. Unit tests

- [x] 3.1 `strata.test.js` covers the gate, `strata.json` seeding (knobs, defaults, malformed reasoning, merge), the override fragment and the loader options. Verify: `node --test strata.test.js` passes.
- [x] 3.2 Live tests in `runtime.live.test.js` drive the real extension and a real pi session against a loopback fake speaking Strata's discovery shape: model resolution, a full run carrying `strata_session`/`strata_priority`, and a context-window override. Verify: they pass with no SDK mocking.
- [x] 3.3 Chart render tests in `charttemplate_test.go`: off-by-default, enabled defaults, reference-only, no-Anthropic-fallback, overrides, bare limits, missing baseUrl/model failure, both-providers failure, env overlay. Verify: `go test ./internal/integration/ -run TestPiStrata` passes.
- [x] 3.4 Run the full suites. Verify: `npm test` in `runtimes/pi` (167 tests) and the manager integration Pi tests pass with no regressions.

## 4. System tests

- [x] 4.1 Not applicable. The runtime change is provider/model resolution, `strata.json` seeding and session-wired request fields, exercised by the live tier against the real SDK and a loopback Strata fake. Nothing here is decided by a cluster: no kubelet, RBAC, informer, pod-lifecycle or context-continuity decision changes. Verify: stated "not applicable" with reasoning.

## 5. Documentation

### Reference Docs

- [x] 5.1 Add a "Strata provider" section to `docs/runtimes/pi.md`: enabling, the extension, baseUrl/model/credential, the feature knobs (reasoning/session/priority/prefix), and limits over the discovered catalog. Verify: the examples match the chart's keys.
- [x] 5.2 Add a `docs/CHANGELOG.md` entry noting the optional Strata provider. Verify: it is in the newest version's Added section.
- [x] 5.3 Re-run `python3 .github/scripts/docs-generate.py` for the new chart values. Verify: `--check` passes.

### Adopter Site

- [x] 5.4 Update the Pi runtime page's "What you get" / "What it needs" content with a Strata entry beside Anthropic and Alibaba. Verify: the tables render and the examples are copy-pasteable.