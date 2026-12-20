## Why

- **Current state**: The Pi runtime ships Anthropic (Claude) as its only configured provider.
- **What changes**: Integrate the published `pi-alibaba-models` pi extension — the same one a pi session uses for Alibaba — so installations can run agents on Qwen models.
- **Who benefits**: Users with an Alibaba Model Studio Coding Plan or Cloud API key gain Qwen model choice without hand-authoring a provider entry.

## What Changes

- Add `pi-alibaba-models` as a pinned dependency of `runtimes/pi` and load it as an extension when enabled.
- Register the extension's `alibaba-plan` / `alibaba-cloud` providers into the runtime's standalone `ModelRuntime`, so model resolution sees the extension's live catalog.
- Seed the credential the extension reads (Plan `auth.json`, Cloud `$DASHSCOPE_API_KEY`) from the chart's credential Secret.
- State chart-set limits through the SDK's `modelOverrides` layer, over the extension's own catalog — never a bare `models` entry that would replace it.
- Add a `pi.alibabaCloud` values section: `enabled` (off by default), `provider`, `model` (Qwen 3.7 Max), `region`, endpoints, limits, `credentialsSecret`.

## Capabilities

### New Capabilities
- `pi-alibaba-cloud-provider`: Alibaba Cloud model support for the Pi runtime through the `pi-alibaba-models` extension — provider selection, credential seeding, region/endpoints, and limit overrides.

### Modified Capabilities

## Impact

| Area | Change |
|---|---|
| Runtime code | New `runtimes/pi/alibaba.js`. `runtime.js`'s `getModelContext` gains an extension branch. `Dockerfile` copies the new module. |
| Chart bundle | `values.yaml` gains `alibabaCloud`. `agentops.piRuntimeEntry` in `chart/templates/_helpers.tpl` renders the extension env. `runtime.yaml` renders the active credential Secret. |
| Reference docs | `docs/runtimes/pi.md` documents Alibaba setup beside Anthropic. |
| Adopter site | The Pi runtime page's provider/credential content gains Alibaba entries. |
| Installation | No change. A bundle-level configuration choice, not an install decision. |
| Runtime contract | `docs/contracts/runtime.md` unchanged. The env surface is the existing one. The extension is an internal provider implementation, not a new contract obligation. |