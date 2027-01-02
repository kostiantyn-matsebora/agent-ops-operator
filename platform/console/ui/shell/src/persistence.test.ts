import { describe, expect, it } from 'vitest'

// NOTHING THE CONSOLE SHOWS IS WRITTEN TO THE BROWSER'S DISK, with the few named
// exceptions below (queryClient.ts says why: the cache holds the YAML of every
// object an operator opened and a transcript of what agents said, and a durability
// promise on that survives a logout).
//
// Held here, over the shell, the SDK and every module, because no one package can
// see the others: Vite reads the sources, so this needs no filesystem access and
// no node types.

const read = (sources: Record<string, string>) => Object.entries(sources)
const sdk = import.meta.glob('../../sdk/src/**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const shell = import.meta.glob('./**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const modules = import.meta.glob('../../../modules/*/ui/src/**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>

describe('nothing is persisted', () => {
  it('imports no persistence anywhere in the app', () => {
    const all = [...read(sdk), ...read(shell), ...read(modules)]
    expect(all.length).toBeGreaterThan(200)
    const offenders: string[] = []
    for (const [path, raw] of all) {
      if (/\.test\.(ts|tsx)$/.test(path)) continue
      // The theme switch is the first thing a viewer may keep, and it is a
      // preference rather than cluster state — so it is excluded by name
      // rather than by loosening the rule.
      if (path.includes('theme')) continue
      // The workspace's pane widths and collapsed states are layout, never
      // conversation state (console-workspace-look: stored per viewer). Guarded
      // both directions in its `safeStorage`, pinned by layout.test.ts.
      if (path.endsWith('ui/layout.ts')) continue
      // The "don't ask again" box on the `/close` confirm dialog is on the same
      // footing as layout: a per-browser convenience, never conversation state
      // (item 22). Guarded both directions the same way in `closeConfirm.ts`.
      if (path.includes('model/closeConfirm')) continue
      // The trace level (full/tools/off) and hide-thinking switch are a
      // viewer's VIEW FILTER, never conversation state (runtime-trace design
      // D9/D10: "the browser holds bounded in-tab history only... the two
      // settings go to localStorage"). Same footing as layout/closeConfirm,
      // guarded both directions the same way in `model/traceSettings.ts`.
      if (path.includes('model/traceSettings')) continue
      // Comments are stripped first: some files SAY localStorage in prose
      // explaining why they do not use it, and a rule its own reasoning trips is
      // a rule people delete.
      const code = raw.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '')
      const uses = /localStorage|sessionStorage|indexedDB|serviceWorker|persistQueryClient/.exec(code)
      if (uses) offenders.push(`${path}: ${uses[0]}`)
    }
    expect(offenders).toEqual([])
  })
})
