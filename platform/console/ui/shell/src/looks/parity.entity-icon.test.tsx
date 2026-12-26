import { describe, expect, it, vi } from 'vitest'
import { act, render } from '@testing-library/react'
import { EntityIcon as ClassicEntityIcon } from './classic/components/Entity'
import { EntityIcon as WorkspaceEntityIcon } from './workspace/pages/config/parts'

// TASK 10.4: both looks resolve the SAME icon for the same (kind, name) —
// this file sits at the seam (looks/), the one place that may name two
// looks, same convention as parity.config.test.tsx/parity.overview-queues.test.tsx.

const KINDS = [
  'pipeline', 'coordinator', 'agentcapability', 'agentprofile', 'agentruntime', 'channel',
  'channeladapter', 'signalsource', 'signaladapter', 'signal', 'conversation', 'mcptoolset', 'mcpconfig',
]

vi.mock('../api/hooks', () => ({
  useVocabulary: () => ({ data: { entries: [], icons: {} } }),
}))

/** What either look's `EntityIcon` drew, reduced to one comparable fact. */
function drawn(container: HTMLElement): string {
  const path = container.querySelector('svg path')
  if (path) return `path:${path.getAttribute('d')}`
  const img = container.querySelector('img')
  if (img) return `image:${img.getAttribute('src')}`
  const span = container.querySelector('span[aria-hidden]')
  if (span) return `text:${span.textContent}`
  return 'none'
}

describe('EntityIcon parity: classic and workspace', () => {
  it.each(KINDS)('draw the same kind default for %s, with no icon declared', (kind) => {
    const a = render(<ClassicEntityIcon kind={kind} name="anything" />)
    const classic = drawn(a.container)
    a.unmount()
    const b = render(<WorkspaceEntityIcon kind={kind} name="anything" />)
    const workspace = drawn(b.container)
    b.unmount()
    expect(classic).not.toBe('none')
    expect(classic).toBe(workspace)
  })

  it('both fall back to the kind default once a declared image fails to load', () => {
    const a = render(<ClassicEntityIcon kind="pipeline" icon="https://example.invalid/icon.png" />)
    act(() => a.container.querySelector('img')!.dispatchEvent(new Event('error')))
    const classic = drawn(a.container)
    a.unmount()
    const b = render(<WorkspaceEntityIcon kind="pipeline" icon="https://example.invalid/icon.png" />)
    act(() => b.container.querySelector('img')!.dispatchEvent(new Event('error')))
    const workspace = drawn(b.container)
    b.unmount()
    expect(classic).not.toBe('none')
    expect(classic).toBe(workspace)
  })
})
