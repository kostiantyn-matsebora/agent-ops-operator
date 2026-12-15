import { describe, expect, it } from 'vitest'
import { BUILTIN_ICONS } from '../icons/builtin'
import { resolveIcon } from './icon'

// `entity-icons`: "An absent, empty, unknown-name or undrawable reference
// SHALL fall back to the kind default." — `resolveIcon`'s own half of that:
// given a fallback, each undrawable case above resolves to it instead of
// `null`.

describe('resolveIcon', () => {
  it('draws a known built-in reference with no need for a fallback', () => {
    expect(resolveIcon('aops:pipeline', 'aops:conversation')).toEqual({ kind: 'path', d: BUILTIN_ICONS.pipeline })
  })

  it('falls back for an unknown built-in name', () => {
    expect(resolveIcon('aops:no-such-name', 'aops:conversation')).toEqual({ kind: 'path', d: BUILTIN_ICONS.conversation })
  })

  it('falls back for an empty reference', () => {
    expect(resolveIcon('', 'aops:conversation')).toEqual({ kind: 'path', d: BUILTIN_ICONS.conversation })
    expect(resolveIcon(undefined, 'aops:conversation')).toEqual({ kind: 'path', d: BUILTIN_ICONS.conversation })
  })

  it('resolves to nothing with no fallback given, same as before', () => {
    expect(resolveIcon('aops:no-such-name')).toBeNull()
    expect(resolveIcon()).toBeNull()
  })

  it('an emoji needs no fallback — it resolves on its own', () => {
    expect(resolveIcon('🔎', 'aops:conversation')).toEqual({ kind: 'text', text: '🔎' })
  })

  // entity-icons design D-11: the browser never fetches a third party for an
  // icon. A URL or a <set>:<name> reference resolves to the console's own
  // /api/icons proxy — never a host outside the console's own origin.
  it('a URL reference resolves through the console origin, never the third party directly', () => {
    expect(resolveIcon('https://example.org/logo.svg', 'aops:conversation')).toEqual({
      kind: 'image',
      src: '/api/icons?ref=' + encodeURIComponent('https://example.org/logo.svg'),
    })
  })

  it('a <set>:<name> reference resolves through the console origin too, no fallback needed', () => {
    expect(resolveIcon('mdi:kubernetes', 'aops:conversation')).toEqual({
      kind: 'image',
      src: '/api/icons?ref=' + encodeURIComponent('mdi:kubernetes'),
    })
  })
})
