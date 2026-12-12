import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClientProvider } from '@tanstack/react-query'
import { createQueryClient } from '../api/queryClient'
import { BUILTIN_ICONS } from '../icons/builtin'
import { NodePanel } from './Panel'
import type { ViewNode } from './types'

// `NodePanel`'s own icon-resolution guard (`entity-icons` D-6): a CRD-kind
// class (Model view, no `glyph` in `NODE_STYLES`) always wears its resolved
// icon through this box. A component or infrastructure class — EVERY class
// `componentsView`/`infrastructureView` ever produce — keeps `glyph` set
// (`graph/shapes.tsx`'s `NODE_STYLES`), so this same code deliberately never
// draws one there (`entity-icons`' own Non-Goals: "Icons for component and
// infrastructure classes… are not domain entities and keep their glyphs").
// `graph/contract.tsx`'s own test proves this end-to-end against the real
// Components/Infrastructure views; this one pins the exact guard so a change
// to it fails here first, whether or not a future Components/Infrastructure
// node ever starts carrying a `node.icon` value (none does today).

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

  it('never draws a resolved icon for a component-class node, even one carrying its own `icon`', () => {
    // `componentNode()` never sets `.icon` today (confirmed in `components.ts`
    // — a gap tracked structurally, out of this test's lane), but the guard
    // itself must hold even if it someday did: `signal-adapter`'s own class
    // glyph wins regardless.
    panel(node({ cls: 'signal-adapter', icon: 'aops:kubernetes' }))
    expect(screen.getByTestId('node-panel')).toHaveTextContent('alertmanager')
    expect(document.querySelector('svg[viewBox="0 0 24 24"]')).toBeNull()
  })

  it('never draws a resolved icon for an infrastructure-class node either', () => {
    panel(node({ cls: 'pod', icon: 'aops:kubernetes' }))
    expect(document.querySelector('svg[viewBox="0 0 24 24"]')).toBeNull()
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
