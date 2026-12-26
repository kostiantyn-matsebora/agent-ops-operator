import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { isConnected, onConnectionChange, subscribe, useLiveConnection } from './live'

class FakeES {
  static instances: FakeES[] = []
  static CLOSED = 2
  static CONNECTING = 0
  readyState = 0
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  closed = false
  listeners: Record<string, (ev: unknown) => void> = {}
  constructor(public url: string) {
    FakeES.instances.push(this)
  }
  addEventListener(n: string, fn: (ev: unknown) => void) {
    this.listeners[n] = fn
  }
  close() {
    this.closed = true
    this.readyState = 2
  }
  emit(n: string, raw: string) {
    this.listeners[n]?.({ data: raw })
  }
}
vi.stubGlobal('EventSource', FakeES)

afterEach(() => {
  FakeES.instances = []
  vi.useRealTimers()
})

describe('the live subscription', () => {
  it('shares one connection across subscribers and closes with the last', () => {
    const a = vi.fn()
    const b = vi.fn()
    const offA = subscribe('delta', a)
    const offB = subscribe('delta', b)
    const offC = subscribe('queues', vi.fn())
    expect(FakeES.instances).toHaveLength(1)
    expect(FakeES.instances[0].url).toBe('/api/stream')
    FakeES.instances[0].emit('delta', '{"n":1}')
    expect(a).toHaveBeenCalledWith({ n: 1 })
    expect(b).toHaveBeenCalledWith({ n: 1 })
    offA()
    FakeES.instances[0].emit('delta', '{"n":2}')
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).toHaveBeenCalledTimes(2)
    offB()
    expect(FakeES.instances[0].closed).toBe(false)
    offC()
    expect(FakeES.instances[0].closed).toBe(true)
  })

  it('drops a frame that is not JSON', () => {
    const h = vi.fn()
    const off = subscribe('x', h)
    FakeES.instances[0].emit('x', 'not json')
    expect(h).not.toHaveBeenCalled()
    off()
  })

  it('reports connection and reconnects with backoff when the browser gives up', () => {
    vi.useFakeTimers()
    const seen: boolean[] = []
    const off = onConnectionChange(() => seen.push(isConnected()))
    const handler = vi.fn()
    const offSub = subscribe('delta', handler)
    const first = FakeES.instances[0]
    first.onopen?.()
    expect(seen).toEqual([true])
    first.readyState = FakeES.CLOSED
    first.onerror?.()
    expect(seen).toEqual([true, false])
    expect(FakeES.instances).toHaveLength(1)
    vi.advanceTimersByTime(1000)
    expect(FakeES.instances).toHaveLength(2)
    // a subscriber is carried to the new connection
    FakeES.instances[1].emit('delta', '1')
    expect(handler).toHaveBeenCalledWith(1)
    // still CONNECTING means the browser retries on its own
    FakeES.instances[1].readyState = FakeES.CONNECTING
    FakeES.instances[1].onerror?.()
    vi.advanceTimersByTime(60_000)
    expect(FakeES.instances).toHaveLength(2)
    offSub()
    off()
  })

  it('backs off, doubling, and holds no timer once nobody listens', () => {
    vi.useFakeTimers()
    const off = subscribe('delta', vi.fn())
    FakeES.instances[0].readyState = FakeES.CLOSED
    FakeES.instances[0].onerror?.()
    vi.advanceTimersByTime(1000)
    FakeES.instances[1].readyState = FakeES.CLOSED
    FakeES.instances[1].onerror?.()
    vi.advanceTimersByTime(1999)
    expect(FakeES.instances).toHaveLength(2)
    vi.advanceTimersByTime(1)
    expect(FakeES.instances).toHaveLength(3)
    off()
    expect(FakeES.instances[2].closed).toBe(true)
  })

  it('does not reopen after the last subscriber left during a backoff', () => {
    vi.useFakeTimers()
    const off = subscribe('delta', vi.fn())
    FakeES.instances[0].readyState = FakeES.CLOSED
    FakeES.instances[0].onerror?.()
    off()
    vi.advanceTimersByTime(60_000)
    expect(FakeES.instances).toHaveLength(1)
  })

  it('useLiveConnection holds the connection open and reports it', () => {
    const { result, unmount } = renderHook(() => useLiveConnection())
    expect(result.current).toBe(false)
    act(() => FakeES.instances[0].onopen?.())
    expect(result.current).toBe(true)
    unmount()
    expect(FakeES.instances[0].closed).toBe(true)
  })
})
