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
