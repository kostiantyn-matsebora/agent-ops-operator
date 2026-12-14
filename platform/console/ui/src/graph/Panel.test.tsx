import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClientProvider } from '@tanstack/react-query'
import { createQueryClient } from '../api/queryClient'
import { BUILTIN_ICONS } from '../icons/builtin'
import { NodePanel } from './Panel'
import type { ViewNode } from './types'

// `NodePanel`'s own icon-resolution guard (`entity-icons` D-6, amended
// 2026-12): a CRD-kind class (Model view, no `glyph` in `NODE_STYLES`)
// always wears its resolved icon through this box. A component or
// infrastructure class (`graph/shapes.tsx`'s `NODE_STYLES`) keeps its own
// `glyph` ONLY while the node carries no `.icon` — `componentNode`/the pod
// builder set one whenever the component names exactly one domain object
// (`implementedIcon`), and that wins instead. `graph/contract.tsx`'s own
// test proves this end-to-end against the real Components/Infrastructure
// views and their fixture topology; this one pins the branch itself.

function node(over: Partial<ViewNode> = {}): ViewNode {
  return { id: 'n', cls: 'signaladapters', name: 'alertmanager', health: 'ok', facts: [], ...over }
}

function panel(n: ViewNode) {
  return render(
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter>
        <NodePanel
          node={n}
          events={0}
          scoped={false}
          spine={false}
          inbound={[]}
          outbound={[]}
          onScope={vi.fn()}
          onReplay={vi.fn()}
          onTogglePod={vi.fn()}
          onHide={vi.fn()}
        />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('NodePanel', () => {
  it("draws a CRD-kind node's resolved icon beside its name", () => {
    panel(node({ cls: 'signaladapters', icon: 'aops:kubernetes' }))
    expect(screen.getByTestId('node-panel')).toHaveTextContent('alertmanager')
    expect(document.querySelector('svg[viewBox="0 0 24 24"] path')?.getAttribute('d')).toBe(BUILTIN_ICONS.kubernetes)
  })

  it("falls back to the CRD kind's own default when the node declares nothing", () => {
    panel(node({ cls: 'signaladapters', icon: undefined }))
    expect(document.querySelector('svg[viewBox="0 0 24 24"] path')?.getAttribute('d')).toBe(BUILTIN_ICONS['signal-adapter'])
  })

  it('keeps a component-class node’s own glyph when it carries no resolved icon', () => {
    panel(node({ cls: 'signal-adapter', icon: undefined }))
    expect(screen.getByTestId('node-panel')).toHaveTextContent('alertmanager')
    expect(document.querySelector('svg[viewBox="0 0 24 24"]')).toBeNull()
  })

  it('draws the resolved icon instead, when a component-class node carries one', () => {
    panel(node({ cls: 'signal-adapter', icon: 'aops:kubernetes' }))
    expect(document.querySelector('svg[viewBox="0 0 24 24"] path')?.getAttribute('d')).toBe(BUILTIN_ICONS.kubernetes)
  })

  it('keeps an infrastructure-class node’s own glyph when it carries no resolved icon', () => {
    panel(node({ cls: 'pod', icon: undefined }))
    expect(document.querySelector('svg[viewBox="0 0 24 24"]')).toBeNull()
  })

  it('draws the resolved icon instead, when an infrastructure-class node carries one', () => {
    panel(node({ cls: 'pod', icon: 'aops:kubernetes' }))
    expect(document.querySelector('svg[viewBox="0 0 24 24"] path')?.getAttribute('d')).toBe(BUILTIN_ICONS.kubernetes)
  })

  // PR #596 review, round 2: the node's own mark correctly keeps its class
  // glyph (the tests above), but a `pod` node's panel still NAMES the
  // Pipeline and Conversation it runs — found still drawing that as plain
  // text on a live Infrastructure tab. Every domain object a fact names
  // draws its own resolved icon, same as any other reference on the console.
  it("draws the named Pipeline's resolved icon beside its fact value, on an infrastructure-class node", () => {
    panel(node({ cls: 'pod', facts: [['Pipeline', 'alert-triage']] }))
    const row = screen.getByText('alert-triage').closest('div')
    expect(row?.querySelector('svg[viewBox="0 0 24 24"] path')).not.toBeNull()
  })

  it("draws the named Conversation's resolved icon, inherited from its own Pipeline fact", () => {
    panel(node({ cls: 'pod', facts: [['Pipeline', 'alert-triage'], ['Conversation', 'triage-sunny-fox']] }))
    const row = screen.getByTestId('panel-fact-conversation')
    expect(row).toHaveTextContent('triage-sunny-fox')
    expect(row.querySelector('svg[viewBox="0 0 24 24"] path')).not.toBeNull()
  })
})
