## Context

The Pi runtime resolves a model through a standalone `ModelRuntime.create({modelsPath, authPath})` in `getModelContext`, before any session or resource loader exists. A resource-loader extension registers providers into the loader's own registry, never that standalone runtime — so loading an extension only in `buildResourceLoader` would leave `getModel` unable to see it.

The published `pi-alibaba-models` extension (npm, MIT) registers two providers: `alibaba-plan` (Coding Plan subscription, Anthropic shape by default, OpenAI for deepseek) and `alibaba-cloud` (pay-per-token, `$DASHSCOPE_API_KEY`). It fetches a live catalog from the endpoint's `/models` list and infers each model's capabilities. It reads its config and credentials from `os.homedir()/.pi/agent`.

## Goals / Non-Goals

**Goals:**
- Integrate the existing `pi-alibaba-models` extension, not a hand-rolled provider entry.
- Ship disabled by default with Qwen 3.7 Max as the default model when enabled.
- Pass provider, model, region, endpoints, limits and credential through Helm values.

**Non-Goals:**
- Changing `docs/contracts/runtime.md`. The env surface is the existing one.
- Adding the extension to the session resource loader. The standalone runtime registration is sufficient for a pod's life.
- Supporting the extension's interactive OAuth login or `/alibaba` command. A pod is headless.

## Decisions

### Load the extension into the standalone ModelRuntime

**Decision:** `alibaba.js` loads the package through the SDK's own `discoverAndLoadExtensions` (jiti compiles its TypeScript) and drains `pendingProviderRegistrations` into the `ModelRuntime` `getModelContext` resolves against.

**Rationale:** Node refuses to strip types under `node_modules`, so the SDK's loader is the only way to import the package. Draining the registrations into the standalone runtime is what makes `getModel` see the providers. Verified live against the pinned SDK.

**Alternative considered:** Add the extension to `buildResourceLoader` only. Rejected because the standalone runtime never sees a loader extension, so `getModel` would throw.

### The extension owns the catalog, the chart owns the limits

**Decision:** Write `models.json` with only `providers[PI_PROVIDER].modelOverrides[PI_MODEL]` for the chart's limits. Never a bare `models` entry.

**Rationale:**
- The SDK's `composeModelProvider` lets the extension's full model definitions win, then applies `modelOverrides` on top, preserving `reasoning`, `compat` and `thinkingLevelMap`.
- A bare `models` entry would replace the catalog with template defaults.
- With no limit declared the provider is omitted from `models.json` entirely. An empty provider config makes the composer throw.

### Seed the credential the extension reads

**Decision:** Before the factory runs, `seedAlibaba` writes Plan's oauth-shaped `auth.json["alibaba-plan"]` (its `refresh` blob carries the endpoints) or sets `$DASHSCOPE_API_KEY` for Cloud.

**Rationale:** The extension's Plan login is interactive. Seeding the credential it already reads makes a pod resolve a model headlessly. A missing key seeds nothing — the runtime fails at START on `PI_API_KEY`, never authenticating as another provider.

### Separate alibabaCloud section, off by default

**Decision:** A `pi.alibabaCloud` values section overrides the top-level Anthropic provider/model/limits/credential only when `enabled: true`.

**Rationale:** Explicit opt-in, fail-closed. One shared helper renders both the bundle CR and the parent `default` copy, so they cannot drift.

## Risks / Trade-offs

| Risk | Mitigation |
|---|---|
| The live catalog fetch fails at startup | The extension falls back to its last-known-good cache, then to a login seed. `getModel` throws if the chosen model is absent, failing the run rather than hanging. |
| The extension's inferred limits drift from a model's real ones | The chart's `contextWindow`/`maxOutputTokens` override via `modelOverrides`. Defaults match the Plan catalog for Qwen 3.7 Max. |
| A future extension version changes its provider ids or env | The dependency is pinned exact. The chart's `provider` value names the id explicitly. |
| `os.homedir()` and `PI_AGENT_DIR` diverge | The runtime's `PI_AGENT_DIR` defaults to `HOME/.pi/agent`, the extension's own path. The image sets `HOME=/data/context`. Tests pin both to one temp dir. |