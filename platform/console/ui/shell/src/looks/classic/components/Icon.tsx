import { useState } from 'react'
import { resolveIcon } from '../../../model/icon'

/**
 * Draws a Pipeline's icon REFERENCE, or nothing.
 *
 * The manager publishes the string and interprets it no further. Resolving it
 * is this surface's job, and this surface can do more than a chat transport
 * can — so it handles every form and falls back rather than failing.
 *
 *   aops:<name>   the built-in set, bundled — no network, works air-gapped
 *   <emoji>       drawn as text
 *   https://…     drawn as an image, fetched and stored by the manager
 *   <lib>:<name>  same: fetched and stored by the manager, never the browser
 *
 * An unknown reference renders nothing at all with no `fallback` given. With
 * one, a failed `aops:` name or image load swaps to it instead
 * (console-entity-icons: "A fetched icon fails to load") — a caller that
 * already knows the entity's kind default passes it.
 */

// The resolution is the model's (model/icon.ts), shared by every look and the
// graph; re-exported so this look's callers keep one import.
export { resolveIcon, type ResolvedIcon } from '../../../model/icon'

export function Icon({ icon, fallback, size = '1em' }: { icon?: string; fallback?: string; size?: string }) {
  const [failed, setFailed] = useState(false)
  const r = resolveIcon(failed ? undefined : icon, fallback)
  if (!r) return null
  if (r.kind === 'path') {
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
        <path d={r.d} />
      </svg>
    )
  }
  if (r.kind === 'image') {
    return (
      <img
        src={r.src}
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
      {r.text}
    </span>
  )
}

// The lane-emoji strip is a naming fact, the model's (model/titles.ts).
export { stripLeadingIcon } from '../../../model/titles'
