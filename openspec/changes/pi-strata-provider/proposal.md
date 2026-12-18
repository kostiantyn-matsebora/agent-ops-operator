## Why

The Pi runtime uses three environment variables for provider configuration: `PI_PROVIDER`, `PI_MODEL`, `PI_API_KEY`. This works for basic OpenAI-compatible endpoints.

Strata needs more. It offers reasoning levels, session management, priority scheduling, and model variant switching. These features require additional request fields that a generic provider cannot send.

This change adds Strata as an optional provider for the Pi runtime. It is disabled by default. Existing installations continue to work unchanged.

## What Changes

- **Add Strata provider support** to `runtimes/pi/`. It becomes an alternative to the default provider configuration.
- **Introduce Helm chart values** under `runtimes.pi.strata`. The values configure `baseUrl`, `apiKey`, `model`, `reasoning`, and session features.
- **Disable by default**. `strata.enabled: false` keeps the existing provider path active unless explicitly opted in.
- **Install `pi-strata` extension** in the runtime image when Strata is enabled. The extension registers as a Pi provider.
- **Map Strata-specific fields** through the runtime's SDK integration. These are `strata_priority`, `strata_session`, `strata_checkpoint`, `strata_drop`, `strata_prefix`.
- **Document configuration** in `docs/runtimes/pi.md` and the chart's `values.yaml` comments.

## Capabilities

### New Capabilities
- `pi-strata-provider`: Strata provider integration for the Pi runtime, including remote endpoint configuration, reasoning level mapping, session management, and advanced request field support

### Modified Capabilities

## Impact

**Code:**
- `runtimes/pi/package.json` — add `pi-strata` dependency (conditional on `strata.enabled`)
- `runtimes/pi/runtime.js` — register Strata provider when configured, map reasoning levels
- `runtimes/pi/Dockerfile` — install `pi-strata` when build arg `ENABLE_STRATA=true`
- `chart/charts/pi/values.yaml` — add `strata` section with `enabled`, `baseUrl`, `apiKey`, `model`, `reasoning`, `session` keys
- `chart/charts/pi/templates/runtime.yaml` — conditionally set `PI_STRATA_*` env vars when `strata.enabled`

**Documentation:**
- `docs/runtimes/pi.md` — add Strata configuration section
- `chart/charts/pi/values.yaml` — inline comments explaining Strata options
- `docs/CHANGELOG.md` — note new optional Strata provider support

**No breaking changes** — Strata is disabled by default, and existing `PI_PROVIDER`/`PI_MODEL`/`PI_API_KEY` configuration continues to work unchanged.
