## Purpose

Enables the Pi runtime to use Strata as a model provider, supporting remote endpoints, reasoning levels, session management, and priority scheduling through configurable Helm chart values.

## ADDED Requirements

### Requirement: Strata provider is disabled by default

The system SHALL NOT configure Strata as a provider unless explicitly enabled through Helm chart values.

#### Scenario: Default installation without Strata

- **WHEN** the Helm chart is installed with default values
- **THEN** the Pi runtime uses the standard provider configuration
- **AND** no Strata-specific environment variables are set

### Requirement: Strata can be enabled via Helm values

The system SHALL configure Strata as the Pi runtime's provider when `runtimes.pi.strata.enabled` is set to `true`.

#### Scenario: Enabling Strata provider

- **WHEN** `runtimes.pi.strata.enabled` is `true`
- **AND** `runtimes.pi.strata.baseUrl` is provided
- **AND** `runtimes.pi.strata.model` is provided
- **THEN** the Pi runtime uses Strata as its provider
- **AND** the runtime sends Strata-specific request fields

### Requirement: Remote endpoint configuration

The system SHALL allow configuration of a remote Strata endpoint through `baseUrl`.

#### Scenario: Configuring remote Strata instance

- **WHEN** `runtimes.pi.strata.baseUrl` is set to a valid HTTP(S) URL
- **THEN** the Pi runtime sends requests to that endpoint
- **AND** the endpoint receives OpenAI-compatible API requests with Strata extensions

### Requirement: API key authentication

The system SHALL require an API key when Strata is enabled.

#### Scenario: Missing API key fails validation

- **WHEN** `runtimes.pi.strata.enabled` is `true`
- **AND** `runtimes.pi.strata.apiKey` is not provided
- **THEN** the Helm chart render fails with an error naming the missing key

### Requirement: Model selection

The system SHALL configure the model identifier for Strata requests.

#### Scenario: Setting the Strata model

- **WHEN** `runtimes.pi.strata.model` is set to a model identifier
- **THEN** the Pi runtime uses that model for all requests

### Requirement: Reasoning level mapping

The system SHALL map Pi's reasoning levels to Strata's reasoning effort and budget tokens.

#### Scenario: Reasoning level translation

- **WHEN** a request specifies a reasoning level (off, minimal, low, medium, high)
- **THEN** the system maps it to Strata's `reasoning_effort` (none, low, medium, high)
- **AND** applies the configured `reasoning_budget_tokens` cap

### Requirement: Session management

The system SHALL support Strata session management when enabled.

#### Scenario: Session ID propagation

- **WHEN** `runtimes.pi.strata.session.enabled` is `true`
- **THEN** each request includes a `strata_session` identifier
- **AND** the session persists across turns within a conversation

### Requirement: Checkpoint control

The system SHALL control checkpoint behavior for compaction and summaries.

#### Scenario: Disabling checkpoints for summaries

- **WHEN** a compaction or summary request is sent
- **THEN** the request includes `strata_checkpoint: false`
- **AND** includes `strata_drop: true` to evict old cached conversations

### Requirement: Prefix caching

The system SHALL support shared prefix caching when enabled.

#### Scenario: Pinning system prompts in cache

- **WHEN** `runtimes.pi.strata.prefix` is set to `system`
- **THEN** system prompts and tool lists are pinned with `strata_prefix`
- **AND** subsequent requests reuse the cached prefix

### Requirement: Priority scheduling

The system SHALL support turn priority when configured.

#### Scenario: Setting request priority

- **WHEN** `runtimes.pi.strata.priority` is configured
- **THEN** requests include `strata_priority` with the configured value
- **AND** Strata schedules turns according to priority bands
