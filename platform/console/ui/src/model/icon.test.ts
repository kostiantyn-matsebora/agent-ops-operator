import { afterEach, describe, expect, it, vi } from 'vitest'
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

  it('a URL or an emoji need no fallback — both resolve on their own', () => {
    expect(resolveIcon('https://example.org/logo.svg', 'aops:conversation')).toEqual({ kind: 'image', src: 'https://example.org/logo.svg' })
    expect(resolveIcon('🔎', 'aops:conversation')).toEqual({ kind: 'text', text: '🔎' })
  })

  it('a <set>:<name> reference resolves through the icon service when one is configured, no fallback needed', () => {
    expect(resolveIcon('mdi:kubernetes', 'aops:conversation')).toEqual({
      kind: 'image',
      src: 'https://api.iconify.design/mdi/kubernetes.svg',
    })
  })

  describe('with the icon service disabled', () => {
    afterEach(() => {
      delete (globalThis as { AGENTOPS_ICON_SERVICE?: string }).AGENTOPS_ICON_SERVICE
      vi.resetModules()
    })

    it('falls back for a <set>:<name> reference that cannot resolve', async () => {
      vi.resetModules()
      ;(globalThis as { AGENTOPS_ICON_SERVICE?: string }).AGENTOPS_ICON_SERVICE = ''
      const { resolveIcon: resolveWithServiceDisabled } = await import('./icon')
      expect(resolveWithServiceDisabled('mdi:kubernetes', 'aops:conversation')).toEqual({ kind: 'path', d: BUILTIN_ICONS.conversation })
    })
  })
})
