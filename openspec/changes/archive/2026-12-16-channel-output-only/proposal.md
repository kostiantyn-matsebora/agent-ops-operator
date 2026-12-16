## Why

A channel adapter is meant to carry a conversation onto a surface. Its contract also lets it write.

- `POST /channel/inbound` pushes a reply into a thread.
- `POST /channel/conversations/{name}/reopen`, `delete` and `reset-context` act on a conversation.
- `POST /channel/read` writes read marks.

So a person's input can reach the manager by two lanes. A reply on a bound thread is a channel inbound or a `chat` signal that carries the thread's `correlationId`. Both are valid today, and the manager answers each with its own rules.

That costs three things.

| Cost | Where it shows |
|---|---|
| Two lanes for one meaning | Echo exclusion, busy-acks and loop guards exist twice, once per lane |
| An adapter is two roles in one | A channel adapter holds write identity, so a surface cannot be served by a pure output consumer |
| Splitting the console is blocked | The console UI must write, and its only write identities are the two adapter tokens, which one container cannot share with another |

The principle this change adopts:

- **A channel is output only.** It consumes the manager's queue and acknowledges.
- **All input is a signal.** A new conversation and a reply are the same lane, told apart by an optional `conversationId` field.
- **Commands on a conversation are manager operations**, not channel traffic.

## What Changes

- **BREAKING** `POST /channel/inbound` is retired. A reply on a bound thread is a `chat` signal carrying the thread's `correlationId` as `initiationId` and the conversation's `ID` in a new optional `conversationId` field that addresses it. This becomes the only lane.
- **BREAKING** `POST /channel/conversations/{name}/reopen`, `delete` and `reset-context` leave the channel contract. They become conversation commands on a manager operations surface.
- **BREAKING** `POST /channel/read` leaves the channel contract. Read marks become a conversation command.
- A manager operations surface carries the conversation commands, with a credential of its own, distinct from the adapter, control-plane and state-read credentials.
  - Every call carries who acted, so the manager records attribution.
  - Every refusal names its reason.
- Replies as signals get two explicit rules.
  - A reply is never suppressed by cooldown because an earlier reply shared its id.
  - A reply is never delivered back to the surface it came from.
- A reply aimed at a Closed conversation has a defined outcome. It does not silently open a new conversation.
- The channel contract keeps what an adapter owes its own operation: the ops read and stream, the acknowledgement, the done report, the channel listing, adapter cursor state and the channel status report.
- The shipped adapters migrate in the same change: Telegram and the console, which stays one process until the console split.
- The channel contract moves to 4.0.0. The signal contract moves to a minor version.

## Capabilities

### New Capabilities

- `conversation-commands`: the manager operations that act on a conversation (close, reopen, delete, reset context, mark read, mark unread), the credential that opens them, and the attribution they record.

### Modified Capabilities

- `channel-adapter-contract`: the inbound route, the conversation verbs and the read report are removed, and the channel is output only.
- `signal-adapter-contract`: a reply is a chat signal addressing a conversation by the new `conversationId` field, the one lane for continuing it, with the cooldown and echo rules for it.
- `chat-signal-origination`: a chat signal covers a reply as well as a new conversation.
- `multi-channel-conversations`: an input reaches every bound channel except the one it came from, for a signal-borne reply.
- `conversation-read-state`: read marks arrive through a conversation command, not the channel contract.
- `conversation-close`: reopen and delete run as conversation commands, and a reply to a Closed conversation has a defined outcome.
- `console-adapter`: the console posts replies as signals and calls the commands, and holds no channel write.
- `telegram-channel-adapter` and `telegram-ingest-router`: replies reach the manager through the signal lane.

The design's first task audits every spec that names a removed route and settles the final list, since a grep also finds `console-application`, `console-live-runs`, `coordination-loop`, `async-operations` and `durable-chat-ops-broker`.

## Impact

**Code**

- `platform/manager`: the channel and signal handlers, the router that serves inbound, ingest for the reply lane, and a new operations surface.
- `channels/telegram` and `signals/telegram`: reply handling moves to the signal side.
- `platform/console`: write calls move to signals and conversation commands.
- `platform/manager/test/conformance` and `test/system`: the fake manager and the system client.
- The chart: a credential Secret and its projection, and the manager's NetworkPolicy and RBAC for the new surface.

**Reference docs made untrue**

- `docs/contracts/channel-adapter.md` and `docs/contracts/signal-adapter.md`
- `docs/contracts.md`, `docs/concepts.md`, `docs/security.md`, `docs/console.md`
- `docs/guides/channel-adapter.md`, `docs/guides/signal-adapter.md`
- `docs/integrations/telegram.md`
- `docs/CHANGELOG.md`, with the upgrade steps for third-party adapters

**Adopter site made untrue**

- The landing page, `docs/introduction.md`, `docs/getting-started.md` and `docs/installation.md`, wherever they describe how a surface sends input.
- `docs/console-guide.md`.

**Compatibility**

- A third-party channel adapter that posts inbound or calls a verb breaks. The changelog states the migration.
- The console split (`console-modular-architecture`) starts after this change lands. It depends on the roles defined here.
