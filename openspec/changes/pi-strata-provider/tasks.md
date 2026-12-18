## 1. Runtime implementation — backend-developer

- [ ] 1.1 Add `pi-strata` npm dependency to `runtimes/pi/package.json` and verify `npm install` succeeds in the runtime directory
- [ ] 1.2 Update `runtimes/pi/runtime.js` to read `PI_STRATA_BASE_URL`, `PI_STRATA_MODEL`, `PI_STRATA_API_KEY` env vars and verify the runtime logs the Strata provider when these are set
- [ ] 1.3 Configure the `pi-strata` extension in `runtime.js` when Strata env vars are present and verify the extension registers as a Pi provider
- [ ] 1.4 Map `PI_STRATA_REASONING`, `PI_STRATA_SESSION`, `PI_STRATA_PRIORITY` env vars to the extension's config and verify the runtime passes these to Strata requests
- [ ] 1.5 Rebuild the runtime image with `ENABLE_STRATA=true` build arg and verify the image includes the `pi-strata` package

## 2. Chart implementation — deployment-engineer

- [ ] 2.1 Add `strata` section to `chart/charts/pi/values.yaml` with `enabled: false`, `baseUrl`, `apiKey`, `model`, `reasoning`, `session`, `priority` keys and verify the default render produces no Strata env vars
- [ ] 2.2 Update `chart/charts/pi/templates/runtime.yaml` to render `PI_STRATA_*` env vars when `strata.enabled` is true and verify the rendered manifest includes the env vars
- [ ] 2.3 Add validation that fails the render when `strata.enabled` is true but `baseUrl`, `model`, or `apiKey` is missing and verify `helm template` fails with a named error
- [ ] 2.4 Add inline comments to `values.yaml` explaining each Strata key and verify the comments match the runtime's env var names

## 3. Unit tests

- [ ] 3.1 Add a test to `runtimes/pi/runtime.test.js` that verifies `getModelContext()` reads `PI_STRATA_*` env vars and configures the Strata provider, run with `node --test runtime.test.js` and verify it passes
- [ ] 3.2 Add a test that verifies the chart renders `PI_STRATA_*` env vars when `strata.enabled: true` and omits them when false, run the chart's render tests and verify they pass
- [ ] 3.3 Add a test that verifies the chart fails when `strata.enabled: true` but required values are absent, run the render tests and verify the failure message names the missing key

## 4. System tests

- [x] 4.1 Not applicable. This change configures a model provider through env vars. Nothing cluster-level (kubelet, RBAC, informer, pod lifecycle, context continuity) changes. The runtime still polls the manager the same way and reports done the same way.

## 5. Documentation

- [ ] 5.1 Add a "Strata provider" section to `docs/runtimes/pi.md` explaining how to enable and configure Strata, verify the section matches the chart's `values.yaml` keys
- [ ] 5.2 Add an entry to `docs/CHANGELOG.md` noting the new optional Strata provider support, verify the entry is in the "Added" section of the newest version
- [ ] 5.3 Re-run `python3 .github/scripts/docs-generate.py` if the change alters a chart value or CRD field, verify no generated blocks are stale
