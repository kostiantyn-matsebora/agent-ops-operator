// THE THEME TOKENS a module may colour with. The values live in the shell's
// stylesheet (the `--ao-*` palette); this is the closed list of NAMES, so a
// module states `token('danger')` and a colour that is not a token is
// unwritable here, and `check-modules` (rule c) refuses a literal colour.
//
// The shell's test asserts every name below is defined in both schemes of the
// palette, so a token renamed there cannot leave a dangling name here.

/** The contract, by group (console-theming: "The theme contract names every semantic token"). */
export const TOKEN_GROUPS = {
  brand: ['brand', 'brand-soft', 'brand-strong', 'on-brand'],
  accent: ['accent', 'accent-soft', 'on-accent'],
  status: ['success', 'warning', 'danger', 'neutral'],
  surfaces: ['canvas', 'surface', 'surface-alt'],
  text: ['text', 'text-subtle'],
  borders: ['border', 'border-strong'],
  code: ['code-bg', 'code-comment', 'code-keyword', 'code-name', 'code-number', 'code-string'],
  graph: ['edge-idle', 'lane-border', 'lane-fill'],
} as const

export type TokenName = (typeof TOKEN_GROUPS)[keyof typeof TOKEN_GROUPS][number]

/** Every token name, flat. tools/lib/rules.mjs reads the groups above from this file's text. */
export const TOKEN_NAMES: readonly TokenName[] = Object.values(TOKEN_GROUPS).flat()

/** The custom property for a token, e.g. `--ao-danger`. */
export function tokenVar(name: TokenName): string {
  return `--ao-${name}`
}

/** A `var()` reference to a token, for an inline style or a stylesheet value. */
export function token(name: TokenName): string {
  return `var(${tokenVar(name)})`
}
