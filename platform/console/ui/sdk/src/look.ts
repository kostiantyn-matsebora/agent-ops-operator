import { createContext, useContext } from 'react'

// THE LOOK CONTEXT: the look in force and the looks the build registers, as the
// shell provides them. A module reads which look it is drawn in; it never
// imports one (design D2). The registry itself — what loads a look — is the
// shell's, so this holds only what a reader needs to know.

export interface LookInfo {
  id: string
  /** What the look switcher shows. */
  label: string
}

export interface LookContextValue {
  active: string
  looks: readonly LookInfo[]
}

export const LookContext = createContext<LookContextValue>({ active: '', looks: [] })

export function useLookContext(): LookContextValue {
  return useContext(LookContext)
}
