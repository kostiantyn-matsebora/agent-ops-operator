import { useState } from 'react'
import { kindIcon, useEntityIcon, type EntityOriginator } from '@agentops/console-sdk/model/entityIcon'
import { resolveIcon } from '@agentops/console-sdk/model/icon'
import { PlainText } from '@agentops/console-sdk/ui/classic/Text'

// THE ONE ENTITY ICON EVERY SURFACE DRAWS, in this look.
//
// Replaces the narrower `PipelineName` (which only ever knew `kind:
// 'pipeline'`). This goes through `useEntityIcon()`/`resolveIcon()` only —
// never a second resolution.
//
// Both look-local `KindGlyph` copies (`Config.tsx`, `config/parts.tsx`) stay,
// as thin wrappers OVER this component with no `name` prop — a kind-level
// heading (the Configuration index, a kind page's own title) names no object
// to resolve an icon against, only the kind itself. Their own former body,
// reading a now-empty `.glyph` off the graph's `NodeStyle`, is gone.
//
// `src/graph/`'s own topology chrome (`classicChrome.tsx`, `graph/Panel.tsx`)
// still binds its `PipelineName` slot to `components/PipelineName.tsx`
// directly — that file stays, unmodified, as the topology chrome's own
// contract (out of this change's lane). This component is the replacement
// everywhere ELSE a look draws an entity's icon or name.

export interface EntityIconProps {
  /** The object's kind — `pipeline`, `conversation`, `channeladapters`, … (`model/entityIcon.ts`'s vocabulary, singular or plural). */
  kind: string
  /** The object's own name — given so this can resolve the icon itself. Omit when `icon` is already known. */
  name?: string
  /** Who a Conversation/Signal inherits from, when the caller already knows it (its originating Pipeline/Coordinator/SignalSource). */
  originator?: EntityOriginator
  /** An already-resolved or already-declared icon reference. Skips this component's own lookup; still falls back to the kind default on an empty value or a failed image load. */
  icon?: string
  size?: string
}

/**
 * One entity's icon, resolved through the one model every surface shares.
 *
 * A caller that already holds the resolved reference (a list row's own
 * `icon`, `useEntityIcon()`'s own return, a vocabulary entry's `icon`) passes
 * it as `icon`; one that only holds `kind`/`name` leaves it undefined and
 * this resolves it itself. Either way the kind's own default is the floor —
 * an `<img>` that 404s or errors swaps to it rather than showing a broken
 * image or nothing at all (`entity-icons`: "A fetched icon fails to load").
 *
 * Always decorative (`aria-hidden`) — a bare icon with no visible name beside
 * it is never used alone; the one folded case (a collapsed nav entry) puts
 * the accessible name on the enclosing control, matching this look's own
 * existing pattern for an icon-only link.
 */
export function EntityIcon({ kind, name, originator, icon, size = '1em' }: Readonly<EntityIconProps>) {
  const entityIcon = useEntityIcon()
  const [failed, setFailed] = useState(false)
  const ref = icon ?? entityIcon(kind, name, originator)
  const fallback = kindIcon(kind)
  const resolved = resolveIcon(failed ? undefined : ref, fallback)
  if (!resolved) return null
  if (resolved.kind === 'path') {
    return (
      <svg
        viewBox="0 0 24 24"
        width={size}
        height={size}
        fill="currentColor"
        aria-hidden
        focusable="false"
        style={{ verticalAlign: '-0.125em', flex: 'none' }}
      >
        <path d={resolved.d} />
      </svg>
    )
  }
  if (resolved.kind === 'image') {
    return (
      <img
        src={resolved.src}
        alt=""
        width={size}
        height={size}
        style={{ verticalAlign: '-0.125em', flex: 'none' }}
        onError={() => setFailed(true)}
      />
    )
  }
  return (
    <span aria-hidden style={{ flex: 'none' }}>
      {resolved.text}
    </span>
  )
}

/** An entity's icon beside its name — the icon decorative, the name what a reader scans. */
export function EntityName({ kind, name, originator, icon, size }: Readonly<EntityIconProps & { name: string }>) {
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
      <EntityIcon kind={kind} name={name} originator={originator} icon={icon} size={size} />
      <PlainText>{name}</PlainText>
    </span>
  )
}
