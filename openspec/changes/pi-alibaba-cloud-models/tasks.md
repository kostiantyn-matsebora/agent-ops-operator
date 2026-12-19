## 1. Runtime integration

- [x] 1.1 Add `pi-alibaba-models` as an exact-pinned dependency of `runtimes/pi` and write `alibaba.js`: the enable gate, package-dir resolution, endpoint/region resolution, credential/config seeding, and registration of the extension's providers into a `ModelRuntime` through the SDK's `discoverAndLoadExtensions`. Verify: `alibaba.test.js` passes.
- [x] 1.2 Branch `runtime.js`'s `getModelContext` on the gate: seed the credential, write only the `modelOverrides` layer, register the extension, resolve the model. The Anthropic/BYOK path is unchanged. Verify: the live tests resolve and run through the real extension.
- [x] 1.3 Copy `alibaba.js` in `runtimes/pi/Dockerfile`. Verify: the file list includes it.

## 2. Chart

- [x] 2.1 Add the `alibabaCloud` section to `chart/charts/pi/values.yaml`: `enabled` (false), `provider` (alibaba-plan), `model` (qwen3.7-max), `region`, endpoint overrides, `contextWindow`/`maxOutputTokens`, `credentialsSecret`. Verify: `helm lint chart` passes.
- [x] 2.2 Render the extension env in `agentops.piRuntimeEntry` (`chart/templates/_helpers.tpl`): `PI_ALIBABA_ENABLED`, region, endpoints, provider/model/limits and the active credential, only when enabled. Verify: the `default` copy carries the same env.
- [x] 2.3 Render the active credential Secret in `chart/charts/pi/templates/runtime.yaml`. Verify: enabled-with-token renders the Alibaba Secret, enabled-without-token references it by name and falls back to nothing.
- [x] 2.4 Add the `pi-alibaba` permutation to `.github/workflows/ci.yml`. Verify: it renders and validates.

## 3. Unit tests

- [x] 3.1 `alibaba.test.js` covers the gate, endpoint resolution, the override fragment and credential seeding (Plan, Cloud, merge, no-key). Verify: `node --test` passes.
- [x] 3.2 Live tests in `runtime.live.test.js` drive the real extension and a real pi session against a loopback fake (catalog fetch, Anthropic and OpenAI shapes): qwen3.7-max resolution with the catalog intact, a full streaming run, deepseek OpenAI routing, and the no-limit catalog window. Verify: they pass with no SDK mocking.
- [x] 3.3 Chart render tests in `charttemplate_test.go`: off-by-default, enabled defaults, reference-only, no-Anthropic-fallback, overrides (cloud/china/endpoints), bare limits, empty provider/model failure, env overlay. Verify: `go test ./internal/integration/ -run TestPi` passes.
- [x] 3.4 Run the full suites. Verify: `npm test` in `runtimes/pi` (157 tests) and the manager integration Pi tests pass with no regressions.

## 4. System tests

- [x] 4.1 Not applicable. The runtime change is provider/model resolution and credential seeding, exercised by the live tier against the real SDK and a loopback provider. Nothing here is decided by a cluster: no kubelet, RBAC, informer, pod-lifecycle or context-continuity decision changes. The image gains a dependency and a module, but the pod's wiring, mounts and lifecycle are unchanged. Verify: stated "not applicable" with reasoning.

## 5. Documentation

### Reference Docs

- [x] 5.1 Update `docs/runtimes/pi.md`: enabling with `pi.alibabaCloud.enabled`, the extension and its two providers, the default model and overrides, region/endpoints, credential seeding, and limits over the catalog. Verify: the examples are accurate.
- [x] 5.2 Re-run `python3 .github/scripts/docs-generate.py` for the new chart values. Verify: `--check` passes.

### Adopter Site

- [x] 5.3 Update the Pi runtime adopter page's provider/credential content with Alibaba entries beside Anthropic. Verify: the site builds and the content is reachable.
- [x] 5.4 Update any "What you get" table or credential example the change touches. Verify: the tables render and the examples are copy-pasteable.