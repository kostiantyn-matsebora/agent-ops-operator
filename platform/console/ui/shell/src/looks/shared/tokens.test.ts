import { describe, expect, it } from 'vitest'
import workspace from './wk.css?raw'
import theme from '../../theme/theme.css?raw'

// What the modules and the SDK draw with, read as text: they use the look's tokens and
// declare none (rule c: a module's colours come from tokens, never its own).
const drawn = import.meta.glob(['../../../../sdk/src/**/*.css', '../../../../../modules/*/ui/src/**/*.css'], {
  query: '?inline', import: 'default', eager: true,
}) as Record<string, string>

// Task 3.9 and design D6: every `--wk-*` token lives in the workspace's own
// stylesheet. The shared theme holds none, so the docs site's copy of the
// shared palette (palette-and-mark.md) needs none either.

const declared = (css: string) => new Set([...css.matchAll(/(--wk-[a-z0-9-]+)\s*:/g)].map((m) => m[1]))
const used = (css: string) => new Set([...css.matchAll(/var\((--wk-[a-z0-9-]+)/g)].map((m) => m[1]))

describe('the workspace tokens', () => {
  it('are absent from the shared theme', () => {
    expect(theme).not.toMatch(/--wk-/)
  })

  it('are each declared in wk.css, and every one used there is declared', () => {
    const d = declared(workspace)
    expect(d.size).toBeGreaterThan(10)
    expect([...used(workspace)].filter((t) => !d.has(t))).toEqual([])
  })

  it('are declared for everything the modules and the SDK draw with', () => {
    expect(Object.keys(drawn).length).toBeGreaterThan(3)
    const d = declared(workspace)
    for (const [file, css] of Object.entries(drawn)) {
      expect([...used(css)].filter((t) => !d.has(t)), file).toEqual([])
      expect([...declared(css)], `${file} declares a token of its own`).toEqual([])
    }
  })

  it('set a dark value for every colour they declare', () => {
    const dark = workspace.slice(workspace.indexOf("[data-theme='dark'] .wk {"))
    const colours = [...workspace.matchAll(/(--wk-[a-z-]+):\s*#[0-9a-f]{3,6};/gi)].map((m) => m[1])
    for (const c of new Set(colours)) expect(dark, c).toContain(`${c}:`)
  })
})
