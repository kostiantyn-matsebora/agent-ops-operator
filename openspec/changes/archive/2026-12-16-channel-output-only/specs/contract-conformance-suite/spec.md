## MODIFIED Requirements

### Requirement: The channel adapter conformance set
A channel adapter under test SHALL demonstrate, against the fake manager:

1. **Long-poll** — it requests operations with a wait, and handles both an empty
   return and a returned operation.
2. **Contract declaration** — it sends `contract=` on the operations request, so
   an implementation reading a retired message field is rejected rather than
   posting empty messages and looking healthy.
3. **Typed message handling** — it renders each message type the contract
   defines from the typed payload, and never requires a pre-rendered text field.
4. **Acknowledgement** — it marks an operation done, and marks it done exactly
   once for a given operation id even when the same operation is delivered
   twice, because operations are at-least-once.
5. **Output only** — it calls no route that accepts a person's message, acts on a
   conversation or records a read mark, and the fake manager answers each such
   route `410` so a call fails the run.
6. **Channel listing and status** — it lists the channels it serves for its
   adapter name and reports configuration validity as a status update rather
   than by crashing.
7. **No relay loop** — an outbound post it makes is never submitted back to the
   manager as input.

#### Scenario: A duplicate operation is acknowledged once and acted on once
- **WHEN** the fake manager delivers the same operation id twice
- **THEN** the adapter's externally visible effect occurs once and the operation is acknowledged, rather than the effect being duplicated

#### Scenario: An adapter that omits the contract declaration is rejected
- **WHEN** an implementation requests operations without declaring `contract=`
- **THEN** the fake manager refuses it and the suite fails that implementation

#### Scenario: Invalid configuration is reported, not fatal
- **WHEN** a served channel carries configuration the adapter cannot accept
- **THEN** the adapter reports the error as a status update and continues serving its other channels

#### Scenario: A retired route fails the run
- **WHEN** an adapter under test posts to a retired inbound, verb or read route
- **THEN** the fake manager answers 410 naming the replacement and the suite fails that implementation
