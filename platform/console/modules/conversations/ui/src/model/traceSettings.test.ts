import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import {
  readHideThinking, readTraceLevel, useTraceSettings, writeHideThinking, writeTraceLevel,
} from './traceSettings'

// Task 4.3: the level and hide-thinking controls, persisted under the
// mockup's own keys (`rt.level`, `rt.hide`), read fresh on every mount so a
// remount — a second conversation's header, a reload — picks up what an
// earlier one saved. `closeConfirm.test.ts`'s pattern: storage failing never
// throws.

describe('readTraceLevel / writeTraceLevel', () => {
  afterEach(() => {
    localStorage.clear()
    vi.restoreAllMocks()
  })

  it('defaults to full with nothing stored', () => {
    expect(readTraceLevel()).toBe('full')
  })

  it('round-trips tools and off', () => {
    writeTraceLevel('tools')
    expect(readTraceLevel()).toBe('tools')
    writeTraceLevel('off')
    expect(readTraceLevel()).toBe('off')
  })

  it('falls back to full on an unrecognised stored value', () => {
    localStorage.setItem('rt.level', 'garbage')
    expect(readTraceLevel()).toBe('full')
  })

  it('reads as the default rather than throwing when storage refuses', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('blocked', 'SecurityError')
    })
    expect(readTraceLevel()).toBe('full')
  })

  it('does not throw when storage refuses the write', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('quota', 'QuotaExceededError')
    })
    expect(() => writeTraceLevel('tools')).not.toThrow()
  })
})

describe('readHideThinking / writeHideThinking', () => {
  afterEach(() => localStorage.clear())

  it('defaults to showing thinking', () => {
    expect(readHideThinking()).toBe(false)
  })

  it('stores the mockup\'s own "1" for on, and anything else reads as off', () => {
    writeHideThinking(true)
    expect(localStorage.getItem('rt.hide')).toBe('1')
    expect(readHideThinking()).toBe(true)
    writeHideThinking(false)
    expect(localStorage.getItem('rt.hide')).toBe('0')
    expect(readHideThinking()).toBe(false)
  })
})

describe('useTraceSettings', () => {
  afterEach(() => localStorage.clear())

  it('starts at the documented defaults', () => {
    const { result } = renderHook(() => useTraceSettings())
    expect(result.current.level).toBe('full')
    expect(result.current.hideThinking).toBe(false)
  })

  it('toggling the level changes what the hook reports immediately', () => {
    const { result } = renderHook(() => useTraceSettings())
    act(() => result.current.setLevel('tools'))
    expect(result.current.level).toBe('tools')
    act(() => result.current.setHideThinking(true))
    expect(result.current.hideThinking).toBe(true)
  })

  it('persists across a REMOUNT — a fresh hook instance reads what an earlier one wrote', () => {
    const first = renderHook(() => useTraceSettings())
    act(() => {
      first.result.current.setLevel('off')
      first.result.current.setHideThinking(true)
    })
    first.unmount()

    // A brand new mount — the same conversation reopened, or a second one's
    // own header — must see the setting the first one saved, not a fresh
    // default: the storage is the shared fact, never a store this hook
    // caches across instances.
    const second = renderHook(() => useTraceSettings())
    expect(second.result.current.level).toBe('off')
    expect(second.result.current.hideThinking).toBe(true)
    second.unmount()
  })

  it('a re-render of the SAME instance keeps the chosen value, not just storage', () => {
    const { result, rerender } = renderHook(() => useTraceSettings())
    act(() => result.current.setLevel('tools'))
    rerender()
    expect(result.current.level).toBe('tools')
  })
})
