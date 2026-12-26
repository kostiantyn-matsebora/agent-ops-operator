import { describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { BUILTIN_ICONS } from '@agentops/console-sdk/icons/builtin'
import { EntityIcon, EntityName } from './Entity'

// Every mention of an entity draws the icon it declares, whether the caller
// knew it or the vocabulary did, and falls back to the kind default otherwise
// (entity-icons: an object declaring nothing still draws something) — and an
// image that fails to load swaps to that same default rather than showing a
// broken image or nothing.

vi.mock('@agentops/console-sdk/model/entityIcon', async () => {
  const actual = await vi.importActual<typeof import('@agentops/console-sdk/model/entityIcon')>('@agentops/console-sdk/model/entityIcon')
  return {
    ...actual,
    useEntityIcon: () => (_kind: string, name?: string) => (name === 'k8s-ops' ? 'aops:kubernetes' : 'aops:pipeline'),
  }
})

describe('EntityName', () => {
  it('carries the icon the caller hands it', () => {
    render(<EntityName kind="pipeline" name="anything" icon="aops:alert" />)
    expect(screen.getByText('anything')).toBeInTheDocument()
    expect(document.querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.alert)
  })

  it('looks the icon up by kind/name otherwise, and falls back to the kind default for an object without one', () => {
    const { unmount } = render(<EntityName kind="pipeline" name="k8s-ops" />)
    expect(document.querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.kubernetes)
    unmount()
    render(<EntityName kind="pipeline" name="plain" />)
    expect(screen.getByText('plain')).toBeInTheDocument()
    expect(document.querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.pipeline)
  })

  it('falls back to the kind default for an unknown kind with no declared icon at all', () => {
    render(<EntityName kind="conversation" name="whatever" icon="" />)
    expect(document.querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.conversation)
  })
})

describe('EntityIcon', () => {
  it('swaps to the kind default once an image reference errors', () => {
    render(<EntityIcon kind="pipeline" icon="https://example.invalid/icon.png" />)
    const img = document.querySelector('img') as HTMLImageElement
    expect(img).toBeInTheDocument()
    act(() => img.dispatchEvent(new Event('error')))
    expect(document.querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.pipeline)
  })

  it('is decorative — never the only name for what it draws', () => {
    render(<EntityIcon kind="pipeline" icon="aops:alert" />)
    expect(document.querySelector('svg')).toHaveAttribute('aria-hidden')
  })
})
