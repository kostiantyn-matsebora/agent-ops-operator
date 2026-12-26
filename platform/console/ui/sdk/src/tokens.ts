// THE THEME TOKENS a module may colour with. The values live in the shell's
// stylesheet (the `--ao-*` palette); this is the closed list of NAMES, so a
// module states `token('danger')` and a colour that is not a token is
// unwritable here, and `check-modules` (rule c) refuses a literal colour.
//
// The shell's test asserts every name below is defined in both schemes of the
// palette, so a token renamed there cannot leave a dangling name here.

export const TOKEN_NAMES = [
  'brand', 'brand-strong', 'brand-soft', 'accent', 'accent-soft', 'on-brand', 'on-accent',
  'success', 'warning', 'danger', 'neutral',
  'surface', 'surface-alt', 'canvas', 'border', 'border-strong', 'text', 'text-subtle',
  'edge-idle', 'lane-fill', 'lane-border',
  'code-bg', 'code-keyword', 'code-string', 'code-number', 'code-name', 'code-comment',
] as const

export type TokenName = (typeof TOKEN_NAMES)[number]

/** The custom property for a token, e.g. `--ao-danger`. */
export function tokenVar(name: TokenName): string {
  return `--ao-${name}`
}

/** A `var()` reference to a token, for an inline style or a stylesheet value. */
export function token(name: TokenName): string {
  return `var(${tokenVar(name)})`
}
