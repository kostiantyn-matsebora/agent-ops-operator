## Purpose

Lets installations run Pi agents on Alibaba Cloud's Qwen models through the published `pi-alibaba-models` extension, configured alongside the existing Anthropic provider.

## ADDED Requirements

### Requirement: Alibaba provider through the pi-alibaba-models extension
The Pi runtime SHALL load the `pi-alibaba-models` extension when enabled and register its providers into the model runtime it resolves against.

#### Scenario: Provider is disabled by default
- **WHEN** an installation does not set `pi.alibabaCloud.enabled` or sets it to `false`
- **THEN** the bundle SHALL render no Alibaba env, credential or Secret
- **AND** the runtime SHALL NOT load the extension and SHALL use the existing Anthropic provider

#### Scenario: Provider is enabled
- **WHEN** an installation sets `pi.alibabaCloud.enabled: true`
- **THEN** the bundle SHALL render `PI_ALIBABA_ENABLED=true` with the chosen provider and model
- **AND** the runtime SHALL register the extension's `alibaba-plan` / `alibaba-cloud` providers into its standalone model runtime
- **AND** model resolution SHALL see the extension's catalog

### Requirement: Model selection
When Alibaba is enabled, the bundle SHALL allow model selection with Qwen 3.7 Max as the default.

#### Scenario: Default model when enabled
- **WHEN** `pi.alibabaCloud.enabled: true` is set and no `pi.alibabaCloud.model` is provided
- **THEN** the bundle SHALL configure `qwen3.7-max`

#### Scenario: Custom model selection
- **WHEN** `pi.alibabaCloud.model` is provided
- **THEN** the bundle SHALL configure the specified model

### Requirement: The extension catalog is preserved
The runtime SHALL NOT replace the extension's model definitions with a bare configuration entry.

#### Scenario: Limits ride the override layer
- **WHEN** the chart states `contextWindow` or `maxOutputTokens`
- **THEN** the runtime SHALL write them as `modelOverrides` for the chosen model
- **AND** the model's `reasoning`, `compat` and `thinkingLevelMap` SHALL come from the extension catalog

#### Scenario: No limit declared
- **WHEN** neither limit is set
- **THEN** the runtime SHALL omit the provider from `models.json`
- **AND** the extension catalog's own limits SHALL stand

### Requirement: Credential handling
The bundle SHALL support Alibaba credentials through the same Secret pattern as Anthropic, and the runtime SHALL seed the credential the extension reads.

#### Scenario: Credential secret configuration
- **WHEN** Alibaba is enabled with `pi.alibabaCloud.credentialsSecret`
- **THEN** the bundle SHALL project the Secret to the runtime env
- **AND** the runtime SHALL seed Plan's `auth.json` or Cloud's `$DASHSCOPE_API_KEY` from it

#### Scenario: No fallback to the Anthropic credential
- **WHEN** Alibaba is enabled without an Alibaba credential
- **THEN** the runtime SHALL NOT use the Anthropic credential
- **AND** the run SHALL fail at start naming the missing credential

### Requirement: Region and endpoints
The bundle SHALL let an installation choose the region and override the endpoints.

#### Scenario: Region selection
- **WHEN** `pi.alibabaCloud.region` is `international` or `china`
- **THEN** the runtime SHALL seed the matching Plan and Cloud endpoints

#### Scenario: Explicit endpoint override
- **WHEN** an explicit endpoint value is provided
- **THEN** it SHALL win over the region default for that half

### Requirement: Token limit configuration
The bundle SHALL support context window and output token limits for Alibaba models, overriding global defaults for this runtime.

#### Scenario: Token limits are configurable
- **WHEN** Alibaba is enabled with `pi.alibabaCloud.contextWindow` and `pi.alibabaCloud.maxOutputTokens`
- **THEN** these values SHALL override any global defaults for this runtime