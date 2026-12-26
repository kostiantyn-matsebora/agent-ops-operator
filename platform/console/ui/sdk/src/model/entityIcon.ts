import { useVocabulary } from '../api/queries'
import { resolveIcon } from './icon'

// THE KIND-DEFAULT TABLE and the one lookup every surface shares
// (`entity-icons`'s "A surface resolves an object's icon in this order",
// `console-entity-icons`'s "One resolution serves every surface").
//
// Both looks call `useEntityIcon()` for the same (kind, name) and get the
// same reference back — a declared icon when the surface can draw it, else
// the kind's default. The topology graph shares the same fallback rule
// through the lower-level `kindIcon`/`resolveIcon` pair directly, since it
// already holds each node's declared icon from the topology payload itself
// and has no need of the vocabulary fetch `useEntityIcon` wraps.

/**
 * The thirteen kind defaults, contract fact, never a surface's own choice
 * (`entity-icons`: "Thirteen kinds have a default icon"). Keyed by both the
 * singular kind name and the plural API kind string (`pipelines`,
 * `channeladapters`, …) the console's own `kind` values already use
 * (`model/config.ts`'s `columnsFor`), so a caller need not normalize first.
 *
 * `ConversationInput` and `ControlPlaneProbe` have no default: no surface
 * shows either, so neither is listed here.
 */
const KIND_DEFAULT: Record<string, string> = {
  pipeline: 'aops:pipeline',
  pipelines: 'aops:pipeline',
  coordinator: 'aops:coordinator',
  coordinators: 'aops:coordinator',
  agentcapability: 'aops:agent-capability',
  agentcapabilities: 'aops:agent-capability',
  agentprofile: 'aops:agent-profile',
  agentprofiles: 'aops:agent-profile',
  agentruntime: 'aops:agent-runtime',
  agentruntimes: 'aops:agent-runtime',
  channel: 'aops:channel',
  channels: 'aops:channel',
  channeladapter: 'aops:channel-adapter',
  channeladapters: 'aops:channel-adapter',
  signalsource: 'aops:signal-source',
  signalsources: 'aops:signal-source',
  signaladapter: 'aops:signal-adapter',
  signaladapters: 'aops:signal-adapter',
  signal: 'aops:signal',
  signals: 'aops:signal',
  conversation: 'aops:conversation',
  conversations: 'aops:conversation',
  mcptoolset: 'aops:mcp-toolset',
  mcptoolsets: 'aops:mcp-toolset',
  mcpconfig: 'aops:mcp-config',
  mcpconfigs: 'aops:mcp-config',
}

/** A kind's default icon reference — `aops:<name>`, or empty for a kind with none. */
export function kindIcon(kind: string): string {
  return KIND_DEFAULT[kind.toLowerCase()] ?? ''
}

/**
 * The eleven authored kinds' plural API kind string — the form
 * `platform/console`'s `(kind, name) -> icon` map keys on
 * (`icons_test.go`'s `elevenAuthoredKinds`). `Conversation` and `Signal`
 * carry no `icon` field (D-3), so they have no entry here either.
 */
const API_KIND: Record<string, string> = {
  pipeline: 'pipelines', pipelines: 'pipelines',
  coordinator: 'coordinators', coordinators: 'coordinators',
  agentcapability: 'agentcapabilities', agentcapabilities: 'agentcapabilities',
  agentprofile: 'agentprofiles', agentprofiles: 'agentprofiles',
  agentruntime: 'agentruntimes', agentruntimes: 'agentruntimes',
  channel: 'channels', channels: 'channels',
  channeladapter: 'channeladapters', channeladapters: 'channeladapters',
  signalsource: 'signalsources', signalsources: 'signalsources',
  signaladapter: 'signaladapters', signaladapters: 'signaladapters',
  mcptoolset: 'mcptoolsets', mcptoolsets: 'mcptoolsets',
  mcpconfig: 'mcpconfigs', mcpconfigs: 'mcpconfigs',
}

/** Who a Conversation or a Signal inherits its icon from, when the caller already knows it. */
export interface EntityOriginator {
  kind: string
  name?: string
}

/**
 * An entity's resolved icon reference — the one lookup every look and the
 * graph share. `(kind, name)` is the object itself; `originator` is the
 * Pipeline/Coordinator a Conversation came from, or the SignalSource a
 * Signal came from, when the caller already holds it (a conversation row
 * already carries its own `pipeline`/`coordinator` field, a signal card its
 * `source`) — a bare conversation/signal name names nothing to look up on
 * its own.
 */
export function useEntityIcon(): (kind: string, name?: string, originator?: EntityOriginator) => string {
  const vocabulary = useVocabulary()
  const declaredOf = (k: string, n?: string): string | undefined => {
    if (!n) return undefined
    const apiKind = API_KIND[k.toLowerCase()]
    if (!apiKind) return undefined
    return vocabulary.data?.icons?.[`${apiKind}/${n}`]
  }
  return (kind: string, name?: string, originator?: EntityOriginator) => {
    const declared = declaredOf(kind, name)
    if (resolveIcon(declared)) return declared as string
    if (originator?.name) {
      // "The resolved icon of the Pipeline or Coordinator" (console-entity-
      // icons) means the ORIGINATOR's own floor, `kindIcon(originator.kind)`
      // — never the conversation/signal's own kind default, which would show
      // a generic glyph for the overwhelmingly common case of an originator
      // that simply never declared a custom icon. The map this reads from
      // (`vocabulary.icons`) can only say whether one was DECLARED, never
      // whether the originator still exists, so the rarer "originator
      // deleted" case floors here too rather than at the conversation's own
      // default — more informative than guessing, in both cases.
      const inherited = declaredOf(originator.kind, originator.name)
      return resolveIcon(inherited) ? (inherited as string) : kindIcon(originator.kind)
    }
    return kindIcon(kind)
  }
}
