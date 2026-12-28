import { beforeEach, describe, expect, it, vi } from 'vitest'
import { renderHook } from '@testing-library/react'
import { kindIcon, useEntityIcon } from './entityIcon'

// `console-entity-icons`'s "One resolution serves every surface": every row
// of its table, plus the two inheriting kinds and a deleted originator.

let icons: Record<string, string> = {}

vi.mock('../api/queries', () => ({
  useVocabulary: () => ({ data: { entries: [], icons } }),
}))

describe('kindIcon', () => {
  it('names a built-in reference for every one of the thirteen kinds', () => {
    const kinds = [
      'pipeline', 'coordinator', 'agentcapability', 'agentprofile', 'agentruntime', 'channel',
      'channeladapter', 'signalsource', 'signaladapter', 'signal', 'conversation', 'mcptoolset', 'mcpconfig',
    ]
    const defaults = kinds.map(kindIcon)
    for (const d of defaults) expect(d).toMatch(/^aops:/)
    // No two kinds share a default (entity-icons: "No two kinds share a default").
    expect(new Set(defaults).size).toBe(kinds.length)
  })

  it('also answers the plural API kind string', () => {
    expect(kindIcon('pipelines')).toBe(kindIcon('pipeline'))
    expect(kindIcon('channeladapters')).toBe(kindIcon('channeladapter'))
  })

  it('names nothing for a kind outside the closed list', () => {
    expect(kindIcon('conversationinput')).toBe('')
    expect(kindIcon('controlplaneprobe')).toBe('')
  })
})

describe('useEntityIcon', () => {
  beforeEach(() => {
    icons = {}
  })

  it('draws a declared built-in reference', () => {
    icons = { 'pipelines/k8s-ops': 'aops:search' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('pipeline', 'k8s-ops')).toBe('aops:search')
  })

  it('draws a declared URL', () => {
    icons = { 'coordinators/triage': 'https://example.org/logo.svg' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('coordinator', 'triage')).toBe('https://example.org/logo.svg')
  })

  it('draws a declared emoji', () => {
    icons = { 'pipelines/alerts': '🔎' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('pipeline', 'alerts')).toBe('🔎')
  })

  it('falls back to the kind default when nothing is declared', () => {
    icons = { 'pipelines/alerts': '' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('pipeline', 'alerts')).toBe('aops:pipeline')
  })

  it('falls back to the kind default for an unknown built-in name', () => {
    icons = { 'pipelines/alerts': 'aops:no-such-name' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('pipeline', 'alerts')).toBe('aops:pipeline')
  })

  it('falls back to the kind default for a name the map never listed', () => {
    icons = {}
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('pipeline', 'ghost')).toBe('aops:pipeline')
  })

  it('falls back to the kind default when called with no name at all', () => {
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('channel')).toBe('aops:channel')
  })

  it('draws a declared icon for every one of the eleven authored kinds, by the plural API key', () => {
    const cases: [string, string][] = [
      ['pipeline', 'pipelines'], ['coordinator', 'coordinators'], ['agentcapability', 'agentcapabilities'],
      ['agentprofile', 'agentprofiles'], ['agentruntime', 'agentruntimes'], ['channel', 'channels'],
      ['channeladapter', 'channeladapters'], ['signalsource', 'signalsources'], ['signaladapter', 'signaladapters'],
      ['mcptoolset', 'mcptoolsets'], ['mcpconfig', 'mcpconfigs'],
    ]
    icons = Object.fromEntries(cases.map(([, api]) => [`${api}/x`, 'aops:search']))
    const { result } = renderHook(() => useEntityIcon())
    for (const [kind] of cases) expect(result.current(kind, 'x')).toBe('aops:search')
  })

  it('a Conversation inherits its originating Pipeline\'s resolved icon', () => {
    icons = { 'pipelines/k8s-ops': 'aops:search' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('conversation', 'conv-1', { kind: 'pipeline', name: 'k8s-ops' })).toBe('aops:search')
  })

  it('a Conversation inherits its originating Coordinator\'s resolved icon', () => {
    icons = { 'coordinators/triage': 'aops:operate' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('conversation', 'conv-1', { kind: 'coordinator', name: 'triage' })).toBe('aops:operate')
  })

  it('a Signal inherits its SignalSource\'s resolved icon', () => {
    icons = { 'signalsources/cron': 'aops:schedule' }
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('signal', 'sig-1', { kind: 'signalsource', name: 'cron' })).toBe('aops:schedule')
  })

  it("falls back to the ORIGINATOR's own kind default, not the conversation's, once named with nothing declared", () => {
    // The overwhelmingly common case: a Pipeline that exists and simply
    // never declared a custom icon. "The resolved icon of the Pipeline"
    // means the Pipeline's own floor (`aops:pipeline`) — showing the
    // generic `aops:conversation` glyph here would defeat the point of
    // this surface for nearly every real conversation.
    icons = {}
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('conversation', 'conv-1', { kind: 'pipeline', name: 'k8s-ops' })).toBe('aops:pipeline')
  })

  it('falls back to its own kind default with no originator named at all', () => {
    const { result } = renderHook(() => useEntityIcon())
    expect(result.current('signal', 'sig-1')).toBe('aops:signal')
  })
})
