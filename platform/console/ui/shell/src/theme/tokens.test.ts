import { describe, expect, it } from 'vitest'
import { TOKEN_NAMES, tokenVar } from '@agentops/console-sdk'
import css from './theme.css?raw'

// The SDK's closed list of token names must name tokens the palette defines, in
// BOTH schemes — a token renamed in theme.css cannot leave a dangling name in
// the SDK. (The palette itself stays the shell's: console-theming.)

describe('the SDK token names', () => {
  const light = css.slice(0, css.indexOf('.pf-v6-theme-dark'))
  const dark = css.slice(css.indexOf('.pf-v6-theme-dark'))

  it.each(TOKEN_NAMES)('%s is defined in the palette', (name) => {
    const prop = tokenVar(name)
    expect(light).toContain(`${prop}:`)
    expect(dark).toContain(`${prop}:`)
  })
})

// THE DEFAULT THEME IS THE STYLESHEET'S PALETTE, VALUE FOR VALUE (console-theming:
// "The default theme is the current palette"). theme.css is what the site copies
// (palette-and-mark.md) and the SDK's DEFAULT_THEME is what the registry holds;
// this keeps the two one palette.
import { DEFAULT_THEME } from '@agentops/console-sdk'

describe('the default theme equals theme.css', () => {
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const split = stripped.indexOf('.pf-v6-theme-dark')
  const declared = (block: string) => {
    const body = block.slice(block.indexOf('{') + 1, block.indexOf('}'))
    return Object.fromEntries([...body.matchAll(/--ao-([\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]))
  }

  it.each([
    ['light', stripped.slice(0, split)],
    ['dark', stripped.slice(split)],
  ] as const)('%s: every token has the value the stylesheet gives it', (scheme, block) => {
    expect(declared(block)).toEqual(DEFAULT_THEME[scheme])
  })
})
