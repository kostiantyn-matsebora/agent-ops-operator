## ADDED Requirements

### Requirement: The specification states the optional trace subscription
The channel adapter specification SHALL state the trace stream as an optional, opt-in subscription with its reach and its lossy delivery. An adapter that does not subscribe SHALL owe nothing new, and the channel SHALL remain output only.

#### Scenario: An existing adapter
- **WHEN** an adapter conformant before this version does not subscribe
- **THEN** it remains conformant
