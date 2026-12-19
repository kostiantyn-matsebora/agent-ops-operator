## Context

The Pi runtime configures providers through three environment variables: `PI_PROVIDER`, `PI_MODEL`, `PI_API_KEY`. This works for OpenAI-compatible endpoints but cannot send Strata-specific fields like `strata_priority`, `strata_session`, or `strata_checkpoint`.

Strata requires additional request fields for reasoning levels, session management, priority scheduling, and prefix caching. The `pi-strata` extension registers Strata as a Pi provider and maps these fields through the SDK.

See proposal.md for motivation and specs/pi-strata-provider/spec.md for requirements.

## Goals / Non-Goals

**Goals:**
- Enable Strata as an optional provider for the Pi runtime
- Configure Strata through Helm chart values under `runtimes.pi.strata`
- Disable by default to preserve existing behavior
- Support remote Strata endpoints via `baseUrl`
- Map reasoning levels, session IDs, checkpoints, and priorities

**Non-Goals:**
- Modify the default provider path when Strata is disabled
- Support multiple simultaneous Strata configurations
- Implement Strata-specific model variant switching (requires UltimateBoomer/Strata fork)
- Change the Pi runtime's tool vocabulary or permission model

## Decisions

### Use the `pi-strata` extension as the provider integration

The `pi-strata` package registers Strata as a Pi provider, maps reasoning levels, manages sessions, and sends Strata-specific request fields. Building this from scratch would duplicate the extension's SDK integration and field mapping.

**Alternative considered:** Implement Strata support directly in `runtimes/pi/runtime.js`. Rejected because the extension already handles the OpenAI-compatible protocol, reasoning level translation, and session lifecycle.

### Disable by default with explicit opt-in

`strata.enabled: false` keeps the existing provider path active. An installer must explicitly set `strata.enabled: true` and provide `baseUrl`, `model`, and `apiKey` to activate Strata.

**Alternative considered:** Enable by default when Strata values are present. Rejected because a partially-configured Strata would fail silently, and explicit opt-in matches the project's "disabled by default" pattern for optional features.

### Map Helm values to `PI_STRATA_*` env, then seed `strata.json`

- The chart renders `PI_STRATA_BASE_URL`, `PI_STRATA_SESSION`, `PI_STRATA_PRIORITY`, `PI_STRATA_PREFIX`, `PI_STRATA_REASONING` and the credential as env when `strata.enabled` is true.
- The extension reads **`strata.json`, never the environment** (its `config.ts` states this).
- So `strata.js` seeds `strata.json` in the agent directory from those env before the factory runs — the same seeding posture `alibaba.js` uses for the Alibaba credential.

**Alternative considered:** Let the extension read env directly. Rejected because it does not — `strata.json` is its only config source.

### Load the extension into BOTH the standalone runtime and the session

- Strata registers a provider **object** whose stream functions add `strata_session`/`strata_priority` from session events (`session_start`, `before_provider_request`).
- `getModelContext` registers it into the standalone `ModelRuntime` so `getModel` resolves the discovered catalog.
- `buildResourceLoader` also loads it (merged with pi-code's extension paths), so the SDK's `ExtensionRunner` re-registers the provider session-wired into that same runtime — the registration that makes a run carry Strata's fields.

**Alternative considered:** Register only into the standalone runtime, as Alibaba does. Rejected because Strata's request fields depend on live session events the standalone registration never receives.

### Fail the render when required values are missing

When `strata.enabled` is true, the chart fails if `baseUrl`, `model`, or `apiKey` is absent. This catches misconfiguration at install time rather than at first request.

**Alternative considered:** Let the runtime fail on missing values. Rejected because a pod that starts but cannot serve requests looks healthy and wastes resources.

## Risks / Trade-offs

**Risk: Strata extension version incompatibility** → Pin the `pi-strata` version in `runtimes/pi/package.json` and test against a known Strata endpoint.

**Risk: Remote endpoint latency** → Document that Strata adds network hops and recommend co-locating the runtime and Strata when possible.

**Trade-off: No model variant switching** → The base `pi-strata` extension does not support Strata's model variant switching. This requires the UltimateBoomer/Strata fork. Document this as a future enhancement.

## Migration Plan

**Deploy:**
1. Add `runtimes.pi.strata` section to `chart/charts/pi/values.yaml`
2. Install the `pi-strata` npm package in `runtimes/pi/`
3. Update `runtimes/pi/runtime.js` to read `PI_STRATA_*` env vars and configure the extension
4. Rebuild the runtime image
5. Deploy with `strata.enabled: true` and required values

**Rollback:**
- Set `strata.enabled: false` in values
- The runtime reverts to the default provider path
- No data migration or state cleanup required

## Open Questions

None. The specs define observable behavior, and the implementation path is clear.
