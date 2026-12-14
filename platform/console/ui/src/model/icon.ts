import { BUILTIN_ICONS } from '../icons/builtin'

// A PIPELINE'S ICON REFERENCE, resolved once for every look and the graph, so
// every surface draws the same thing or nothing.
//
// The manager publishes the string and interprets it no further:
//
//   aops:<name>   the built-in set, bundled — no network, works air-gapped
//   <emoji>       drawn as text
//   https://…     drawn as an image, fetched and stored by the MANAGER
//   <lib>:<name>  same: fetched and stored by the manager, never the browser
//
// NOTHING FAILS OVER AN ICON. An unknown reference resolves to nothing.
//
// entity-icons design D-11: the browser never fetches a third party for an
// icon. A non-aops: reference resolves to an image pointed at the console's
// own /api/icons?ref= proxy, which forwards to the manager's /state/icons
// — the manager fetched and stored the bytes once, at the object's own
// create or update, keyed on the reference.

/** A reference is a URL when it names a scheme a browser can fetch. */
function isUrl(ref: string) {
  return /^https?:\/\//i.test(ref)
}

/** `prefix:name`, where the prefix is a set rather than a URL scheme. */
function named(ref: string): { prefix: string; name: string } | null {
  const m = /^([a-z0-9-]+):([a-z0-9-]+)$/i.exec(ref)
  return m ? { prefix: m[1].toLowerCase(), name: m[2].toLowerCase() } : null
}

/** What a reference resolves to, for whichever surface draws it: a bundled path, a fetched image, or text. */
export type ResolvedIcon = { kind: 'path'; d: string } | { kind: 'image'; src: string } | { kind: 'text'; text: string }

/** One attempt at a reference, with no fallback — `resolveIcon`'s whole job minus the fallback. */
function resolveOnce(icon?: string): ResolvedIcon | null {
  const ref = icon?.trim()
  if (!ref) return null
  const set = named(ref)
  // The built-in set. Bundled, so it needs nothing and cannot 404.
  if (set?.prefix === 'aops') {
    const d = BUILTIN_ICONS[set.name]
    return d ? { kind: 'path', d } : null
  }
  // A URL or a <set>:<name> reference: never fetched by this browser, same
  // console-origin proxy either way, so the resolved src never names a host
  // outside the console's own origin.
  if (isUrl(ref) || set) {
    return { kind: 'image', src: '/api/icons?ref=' + encodeURIComponent(ref) }
  }
  // Anything else is text — which is what an emoji is.
  return { kind: 'text', text: ref }
}

/**
 * One resolution for the list and the graph, so both draw the same thing or
 * nothing — `entity-icons`'s one resolution order: the declared reference
 * when the surface can draw it, else `fallback` (the kind's default).
 *
 * `fallback` is resolved the same way, so a bad default fails exactly as
 * loudly as a bad declaration: never. An empty reference, an unknown `aops:`
 * name, and a `<set>:<name>` form with the icon service disabled all land
 * here with nothing drawable, and all three fall back the same way.
 */
export function resolveIcon(icon?: string, fallback?: string): ResolvedIcon | null {
  return resolveOnce(icon) ?? (fallback ? resolveOnce(fallback) : null)
}

