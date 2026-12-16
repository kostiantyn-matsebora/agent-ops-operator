## MODIFIED Requirements

### Requirement: A thread entry is fanned out once, in causal order
Every thread entry (an input, a run reply, an escalation, a notice) SHALL be enqueued from one function to the `out.<channel>` queue of each channel bound to the conversation, except the surface it entered on.

That surface is the channel the entry's signal names in its `agentops.dev/channel` label, and it is excepted unless its adapter declares `echoesOwnMessages: false`.

The order in which entries are enqueued SHALL be the order in which they happened. No other code path SHALL enqueue a thread entry. The reconciler MAY call the same function as a backstop.

#### Scenario: An answer precedes the hand-back its turn caused
- **WHEN** a run finishes without a move and the manager appends its corrective input
- **THEN** every bound channel's queue holds the run's reply before the corrective input

#### Scenario: Entries reach each bound channel once
- **WHEN** an entry is recorded for a conversation bound to two channels
- **THEN** each channel's queue holds it once, except the surface it entered on
