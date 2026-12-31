## ADDED Requirements

### Requirement: The specification states the optional run trace
The runtime specification SHALL state the trace post, its event vocabulary, bounds and failure behaviour as an optional capability. It SHALL allow this one transport beside stdout, and SHALL limit its ban on tool input and output to the run report.

#### Scenario: An untraced runtime
- **WHEN** a runtime conformant before this version emits no trace
- **THEN** it remains conformant
