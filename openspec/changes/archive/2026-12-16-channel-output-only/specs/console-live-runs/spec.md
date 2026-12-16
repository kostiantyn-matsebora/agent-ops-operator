## RENAMED Requirements

- FROM: `### Requirement: The composer follows the channel contract`
- TO: `### Requirement: The composer follows the signal contract`

## MODIFIED Requirements

### Requirement: The composer follows the signal contract
Messages typed in the console SHALL be submitted as reply signals through `POST /signal/inbound`, carrying the conversation's `correlationId` and `conversationId`, entering the same lane as any other surface's reply and preserving serial and busy-ack semantics.

The console SHALL never re-ingest its own outbound posts, and SHALL deduplicate at-least-once op delivery by op id.

Conversations the console started SHALL have a live composer without further wiring. For conversations started elsewhere on pipelines that do not list the console channel, the composer SHALL be absent with the reason and the exact patch that would join it.

#### Scenario: A reply travels the normal path
- **WHEN** a user sends a message in a joined conversation
- **THEN** it is queued and acked exactly as a reply from any other surface

#### Scenario: Redelivery renders once
- **WHEN** a send op is delivered twice
- **THEN** the transcript shows it once

#### Scenario: No relay loop
- **WHEN** the console receives its own outbound post, or a relay from another bound channel
- **THEN** it renders it, attributed, and never feeds it back to the manager as a signal
