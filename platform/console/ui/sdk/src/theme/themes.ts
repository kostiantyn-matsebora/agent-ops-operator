import { TOKEN_NAMES, tokenVar, type TokenName } from '../tokens'

// THE THEME REGISTRY (console-theming).
//
// A theme is a named set of values for every token of the contract
// (tokens.ts), in both colour schemes, and carries no markup and no layout.
// Adding one is one definition and one entry in THEMES; no module, look or
// shell source changes, because they all draw with the tokens.
//
// The colour scheme (useTheme.ts), the theme (here) and the look (useLook.ts)
// are three independent choices.

export type Scheme = 'light' | 'dark'
export type TokenValues = Readonly<Record<TokenName, string>>

export interface Theme {
  id: string
  /** What the theme control shows. */
  label: string
  light: TokenValues
  dark: TokenValues
}

/**
 * Refuses a theme that omits a token, naming the theme and the token. Returns
 * the theme, so a registry reads `[defineTheme({...})]`.
 */
export function defineTheme(theme: Theme): Theme {
  for (const scheme of ['light', 'dark'] as const) {
    for (const name of TOKEN_NAMES) {
      const v = theme[scheme]?.[name]
      if (typeof v !== 'string' || v.trim() === '') {
        throw new Error(`theme "${theme.id}" is missing ${tokenVar(name)} in ${scheme}`)
      }
    }
  }
  return theme
}

/** A registry: ids are unique, and every theme is complete. */
export function createThemeRegistry(themes: readonly Theme[]): readonly Theme[] {
  const seen = new Set<string>()
  for (const t of themes) {
    defineTheme(t)
    if (seen.has(t.id)) throw new Error(`theme "${t.id}" is registered twice`)
    seen.add(t.id)
  }
  return themes
}

/**
 * THE DEFAULT THEME: the console's palette from before theming, values
 * unchanged. shell/src/theme/theme.css states the same values as CSS (it is
 * what the site copies — palette-and-mark.md), and a shell test holds the two
 * identical, so a token changed in one cannot drift from the other.
 */
export const DEFAULT_THEME: Theme = defineTheme({
  id: 'default',
  label: 'Default',
  light: {
    'brand': '#0d7d76', 'brand-strong': '#0a615c', 'brand-soft': '#d3ece9',
    'accent': '#6b4bd6', 'accent-soft': '#e9e3fb',
    'on-brand': 'var(--ao-surface)', 'on-accent': 'var(--ao-surface)',
    'success': '#1f7a4d', 'warning': '#c47a00', 'danger': '#b32c3f', 'neutral': '#737b82',
    'surface': '#ffffff', 'surface-alt': '#f3f5f6', 'canvas': '#eef1f2',
    'border': '#cfd6da', 'border-strong': '#9aa4ab',
    'text': '#16191c', 'text-subtle': '#5c656d',
    'edge-idle': '#b6c0c6', 'lane-fill': '#ffffff', 'lane-border': '#d5dcdf',
    'code-bg': '#f6f8f8', 'code-keyword': '#8250c8', 'code-string': '#1f7a4d',
    'code-number': '#a8500b', 'code-name': '#0a615c', 'code-comment': '#6a7178',
  },
  dark: {
    'brand': '#43c9bd', 'brand-strong': '#7fded5', 'brand-soft': '#123b39',
    'accent': '#a996f5', 'accent-soft': '#2a2350',
    'on-brand': 'var(--ao-canvas)', 'on-accent': 'var(--ao-canvas)',
    'success': '#6fd9a0', 'warning': '#e0a63c', 'danger': '#e85a78', 'neutral': '#9aa4ab',
    'surface': '#1b1f22', 'surface-alt': '#23282c', 'canvas': '#14171a',
    'border': '#3a4247', 'border-strong': '#5c666d',
    'text': '#e8ecee', 'text-subtle': '#a5b0b7',
    'edge-idle': '#4a545b', 'lane-fill': '#1f2427', 'lane-border': '#363f44',
    'code-bg': '#14181b', 'code-keyword': '#c3a6f5', 'code-string': '#7fd7a4',
    'code-number': '#e8b06a', 'code-name': '#6fd8cd', 'code-comment': '#8b959c',
  },
})

/** The themes this build registers. Adding one is an entry here. */
export const THEMES: readonly Theme[] = createThemeRegistry([DEFAULT_THEME])

/** The theme for a viewer who chose none, on an install that named none. */
export const BUILD_DEFAULT_THEME = 'default'

/** The CSS that puts a theme in force: one block per scheme, keyed by the root's attributes. */
export function themeCss(theme: Theme): string {
  const block = (scheme: Scheme) =>
    `html[data-palette="${theme.id}"].pf-v6-theme-${scheme} {\n` +
    TOKEN_NAMES.map((n) => `  ${tokenVar(n)}: ${theme[scheme][n]};`).join('\n') +
    '\n}\n'
  return block('light') + block('dark')
}
