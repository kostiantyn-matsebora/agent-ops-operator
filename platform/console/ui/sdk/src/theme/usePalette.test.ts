import { beforeEach, describe, expect, it } from 'vitest'
import { THEME_STORAGE_KEY, applyPalette, resolvePalette, themeFromQuery, usePaletteStore, type PaletteInputs } from './usePalette'
import { DEFAULT_THEME, type Theme } from './themes'

const registered = ['default', 'dusk', 'paper']
const base = { registered, buildDefault: 'default' }

// The resolution table: every row is one input combination, in order of
// precedence. A name that is not registered at any step is skipped.
const TABLE: [string, Partial<PaletteInputs>, string, string, boolean][] = [
  // [case, inputs, theme, source, staleStored]
  ['query over stored, install and build', { query: 'paper', stored: 'dusk', installDefault: 'dusk' }, 'paper', 'query', false],
  ['stored over install and build', { stored: 'dusk', installDefault: 'paper' }, 'dusk', 'stored', false],
  ['install over build', { installDefault: 'paper' }, 'paper', 'install', false],
  ['build when nothing names a theme', {}, 'default', 'build', false],
  ['unknown query skipped, stored wins', { query: 'sparkly', stored: 'dusk', installDefault: 'paper' }, 'dusk', 'stored', false],
  ['unknown query skipped, install wins', { query: 'sparkly', installDefault: 'paper' }, 'paper', 'install', false],
  ['unknown query skipped, build wins', { query: 'sparkly' }, 'default', 'build', false],
  ['unknown stored skipped and marked, install wins', { stored: 'retired', installDefault: 'paper' }, 'paper', 'install', true],
  ['unknown stored skipped and marked, build wins', { stored: 'retired' }, 'default', 'build', true],
  ['unknown stored still marked when the query wins', { query: 'dusk', stored: 'retired' }, 'dusk', 'query', true],
  ['unknown install skipped', { stored: 'retired', installDefault: 'sparkly' }, 'default', 'build', true],
  ['unknown at every step falls to build', { query: 'a', stored: 'b', installDefault: 'c' }, 'default', 'build', true],
]

describe('the resolution order', () => {
  it.each(TABLE)('%s', (_case, inputs, theme, source, staleStored) => {
    expect(resolvePalette({ ...base, ...inputs })).toEqual({ theme, source, staleStored })
  })
})

describe('the store', () => {
  beforeEach(() => {
    localStorage.clear()
    usePaletteStore.setState({ choice: undefined, forced: undefined })
  })

  it('persists the choice under its own key, never the query override', () => {
    usePaletteStore.getState().force('paper')
    expect(localStorage.getItem(THEME_STORAGE_KEY) ?? '').not.toContain('forced')
    usePaletteStore.getState().choose('dusk')
    expect(JSON.parse(localStorage.getItem(THEME_STORAGE_KEY)!).state).toEqual({ choice: 'dusk' })
  })

  it('leaves the stored choice alone when the query overrides', () => {
    usePaletteStore.getState().choose('dusk')
    usePaletteStore.getState().force('paper')
    expect(usePaletteStore.getState()).toMatchObject({ choice: 'dusk', forced: 'paper' })
  })

  it('ends the override when the viewer chooses, and forgets a stale choice', () => {
    usePaletteStore.getState().force('paper')
    usePaletteStore.getState().choose('dusk')
    expect(usePaletteStore.getState()).toMatchObject({ choice: 'dusk', forced: undefined })
    usePaletteStore.getState().forget()
    expect(usePaletteStore.getState().choice).toBeUndefined()
  })

  it('does not touch the colour scheme or the look keys', () => {
    usePaletteStore.getState().choose('dusk')
    expect(localStorage.getItem('agentops-console-theme')).toBeNull()
    expect(localStorage.getItem('agentops-console-look')).toBeNull()
  })
})

describe('the query parameter and the root', () => {
  it('reads theme from the query string', () => {
    expect(themeFromQuery('?theme=dusk&x=1')).toBe('dusk')
    expect(themeFromQuery('?theme=')).toBeUndefined()
    expect(themeFromQuery('?look=classic')).toBeUndefined()
  })

  it('names the theme on <html> and carries the css of every registered theme but the build default', () => {
    const dusk: Theme = { ...DEFAULT_THEME, id: 'dusk', label: 'Dusk' }
    applyPalette('dusk', [DEFAULT_THEME, dusk], 'default')
    expect(document.documentElement.getAttribute('data-palette')).toBe('dusk')
    const css = document.getElementById('ao-theme-tokens')!.textContent!
    expect(css).toContain('data-palette="dusk"')
    expect(css).not.toContain('data-palette="default"')
    applyPalette('default', [DEFAULT_THEME, dusk], 'default')
    expect(document.documentElement.getAttribute('data-palette')).toBe('default')
    expect(document.querySelectorAll('#ao-theme-tokens')).toHaveLength(1)
  })
})
