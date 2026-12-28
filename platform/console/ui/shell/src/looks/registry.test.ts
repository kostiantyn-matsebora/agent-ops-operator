import { describe, expect, it } from 'vitest'
import { BUILD_DEFAULT_LOOK, LOOKS } from './registry'

describe('the look registry', () => {
  it('lists workspace alone: classic is removed, the registry stays', () => {
    expect(LOOKS.map((l) => [l.id, l.label])).toEqual([['workspace', 'Workspace']])
  })

  it('defaults to workspace, the registered look a first visit opens in since task 7.4', () => {
    expect(BUILD_DEFAULT_LOOK).toBe('workspace')
    expect(LOOKS.map((l) => l.id)).toContain(BUILD_DEFAULT_LOOK)
  })

  it('registers each identifier once', () => {
    const ids = LOOKS.map((l) => l.id)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('loads each look as a shell and nothing else: its pages are the modules', async () => {
    for (const look of LOOKS) {
      const mod = await look.load()
      expect(typeof mod.Shell, look.id).toBe('function')
      expect(Object.keys(mod), look.id).toEqual(['Shell'])
    }
  })
})
