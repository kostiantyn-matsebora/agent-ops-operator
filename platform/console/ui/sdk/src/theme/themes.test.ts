import { describe, expect, it } from 'vitest'
import { TOKEN_GROUPS, TOKEN_NAMES, tokenVar } from '../tokens'
import { BUILD_DEFAULT_THEME, DEFAULT_THEME, THEMES, createThemeRegistry, defineTheme, themeCss, type Theme } from './themes'

// THE THEME CONTRACT (console-theming). The list below is written out here on
// purpose: a token added to or dropped from the contract must change this test
// too, so the change is a visible decision.
const CONTRACT = [
  '--ao-brand', '--ao-brand-soft', '--ao-brand-strong', '--ao-on-brand',
  '--ao-accent', '--ao-accent-soft', '--ao-on-accent',
  '--ao-success', '--ao-warning', '--ao-danger', '--ao-neutral',
  '--ao-canvas', '--ao-surface', '--ao-surface-alt',
  '--ao-text', '--ao-text-subtle',
  '--ao-border', '--ao-border-strong',
  '--ao-code-bg', '--ao-code-comment', '--ao-code-keyword', '--ao-code-name', '--ao-code-number', '--ao-code-string',
  '--ao-edge-idle', '--ao-lane-border', '--ao-lane-fill',
]

describe('the contract', () => {
  it('names exactly the tokens the specification lists, in eight groups', () => {
    expect(TOKEN_NAMES.map(tokenVar).sort()).toEqual([...CONTRACT].sort())
    expect(Object.keys(TOKEN_GROUPS)).toEqual(['brand', 'accent', 'status', 'surfaces', 'text', 'borders', 'code', 'graph'])
  })
})

describe('the default theme', () => {
  it.each(['light', 'dark'] as const)('defines every contract token in %s, and nothing else', (scheme) => {
    expect(Object.keys(DEFAULT_THEME[scheme]).map((n) => `--ao-${n}`).sort()).toEqual([...CONTRACT].sort())
    for (const name of TOKEN_NAMES) expect(DEFAULT_THEME[scheme][name], name).toMatch(/\S/)
  })

  it('is registered, and is the build default', () => {
    expect(THEMES.map((t) => t.id)).toContain(BUILD_DEFAULT_THEME)
    expect(THEMES.find((t) => t.id === BUILD_DEFAULT_THEME)).toBe(DEFAULT_THEME)
  })
})

describe('registration', () => {
  const complete = (id: string): Theme => ({ id, label: id, light: DEFAULT_THEME.light, dark: DEFAULT_THEME.dark })

  it('refuses a theme missing a token, naming the theme and the token', () => {
    const { danger: _d, ...light } = DEFAULT_THEME.light
    expect(() => defineTheme({ ...complete('sparkly'), light: light as Theme['light'] })).toThrow('theme "sparkly" is missing --ao-danger in light')
    const { 'code-name': _c, ...dark } = DEFAULT_THEME.dark
    expect(() => createThemeRegistry([complete('a'), { ...complete('b'), dark: dark as Theme['dark'] }])).toThrow('theme "b" is missing --ao-code-name in dark')
  })

  it('refuses a blank value and a repeated id', () => {
    expect(() => defineTheme({ ...complete('x'), light: { ...DEFAULT_THEME.light, text: ' ' } })).toThrow('--ao-text')
    expect(() => createThemeRegistry([complete('a'), complete('a')])).toThrow('registered twice')
  })

  it('accepts a complete theme with no other change', () => {
    expect(createThemeRegistry([DEFAULT_THEME, complete('extra')]).map((t) => t.id)).toEqual(['default', 'extra'])
  })

  it('renders a theme as one block per scheme over the root attributes', () => {
    const css = themeCss(complete('extra'))
    expect(css).toContain('html[data-palette="extra"].pf-v6-theme-light {')
    expect(css).toContain('html[data-palette="extra"].pf-v6-theme-dark {')
    expect(css.match(/^ {2}--ao-[\w-]+:/gm)).toHaveLength(TOKEN_NAMES.length * 2)
  })
})

// The status ramp (console-theming: "stays distinguishable without hue").
function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a: string, b: string) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}
const STATUS = ['success', 'warning', 'danger', 'neutral'] as const
/** The least contrast two statuses must show against each other once hue is removed. */
export const MIN_STATUS_STEP = 1.15

describe('the status ramp', () => {
  it.each(THEMES.flatMap((t) => (['light', 'dark'] as const).map((s) => [t.id, s, t] as const)))(
    '%s %s: each status reaches 3:1 against its surface',
    (_id, scheme, theme) => {
      for (const s of STATUS) expect(contrast(theme[scheme][s], theme[scheme].surface), s).toBeGreaterThanOrEqual(3)
    },
  )

  it.each(THEMES.flatMap((t) => (['light', 'dark'] as const).map((s) => [t.id, s, t] as const)))(
    '%s %s: the four statuses separate in lightness alone',
    (_id, scheme, theme) => {
      for (let i = 0; i < STATUS.length; i++) {
        for (let j = i + 1; j < STATUS.length; j++) {
          const c = contrast(theme[scheme][STATUS[i]], theme[scheme][STATUS[j]])
          expect(c, `${STATUS[i]} vs ${STATUS[j]}`).toBeGreaterThanOrEqual(MIN_STATUS_STEP)
        }
      }
    },
  )
})
