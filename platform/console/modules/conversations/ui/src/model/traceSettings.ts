import { useCallback, useState } from 'react'

// LEVEL AND HIDE-THINKING: a viewer's own filter on what the live trace
// draws, never the manager's — "everything is sent, the switch only filters
// this view" (runtime-trace design D9). A per-browser convenience, the same
// category as `closeConfirm.ts`'s opt-out: guarded against a full or
// disabled store, which simply forgets rather than breaking the view.
//
// The keys and the `'1'` value match the mockup's own scheme
// (`openspec/changes/runtime-trace/mockup/runtime-trace.html`) so a later
// change can still read a setting this one wrote.
//
// Read fresh on every mount rather than cached in a module-level store: the
// decision to share is the localStorage key, not a store every conversation's
// thread would otherwise have to agree to use for one header control
// (console review criterion: "state stays local until sharing is a
// decision").

export type TraceLevel = 'full' | 'tools' | 'off'

const LEVEL_KEY = 'rt.level'
const HIDE_KEY = 'rt.hide'

export function readTraceLevel(): TraceLevel {
  try {
    const v = localStorage.getItem(LEVEL_KEY)
    return v === 'tools' || v === 'off' ? v : 'full'
  } catch {
    return 'full'
  }
}

export function writeTraceLevel(level: TraceLevel): void {
  try {
    localStorage.setItem(LEVEL_KEY, level)
  } catch {
    // The view already applied it this time; the next mount defaults again.
  }
}

export function readHideThinking(): boolean {
  try {
    return localStorage.getItem(HIDE_KEY) === '1'
  } catch {
    return false
  }
}

export function writeHideThinking(hide: boolean): void {
  try {
    localStorage.setItem(HIDE_KEY, hide ? '1' : '0')
  } catch {
    // Same as writeTraceLevel: the control already reflects it this time.
  }
}

/**
 * The header's own level and hide-thinking controls, backed by
 * localStorage. A fresh mount (a reload, a second tab, this hook used by a
 * different conversation's header) re-reads the same two keys, so the
 * setting outlives any one component instance.
 */
export function useTraceSettings(): {
  level: TraceLevel
  setLevel: (level: TraceLevel) => void
  hideThinking: boolean
  setHideThinking: (hide: boolean) => void
} {
  const [level, setLevelState] = useState<TraceLevel>(readTraceLevel)
  const [hideThinking, setHideState] = useState<boolean>(readHideThinking)

  const setLevel = useCallback((l: TraceLevel) => {
    writeTraceLevel(l)
    setLevelState(l)
  }, [])

  const setHideThinking = useCallback((hide: boolean) => {
    writeHideThinking(hide)
    setHideState(hide)
  }, [])

  return { level, setLevel, hideThinking, setHideThinking }
}
