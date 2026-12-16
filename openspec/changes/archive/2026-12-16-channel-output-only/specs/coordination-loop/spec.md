## MODIFIED Requirements

### Requirement: A conversation never receives its own output as input

A reply signal SHALL be refused when its origin surface is the target conversation itself, and the manager SHALL never append a root's own result to the root.

The refusal SHALL drop the signal with reason `self_input`, record it on its `Signal`, and append no input.

#### Scenario: Self-input refused
- **WHEN** a reply names a thread and carries an origin identifying the same conversation
- **THEN** it is refused with reason `self_input`, and no input is appended
