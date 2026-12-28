import { createContext, useContext } from 'react'
import type { Theme } from './theme/themes'
import { DEFAULT_THEME, THEMES } from './theme/themes'

// THE THEME CONTEXT: the theme in force and the themes the build registers, as
// the shell resolves them. The colour scheme and the look have their own.

export interface PaletteContextValue {
  active: string
  themes: readonly Theme[]
}

export const PaletteContext = createContext<PaletteContextValue>({ active: DEFAULT_THEME.id, themes: THEMES })

export function usePaletteContext(): PaletteContextValue {
  return useContext(PaletteContext)
}
