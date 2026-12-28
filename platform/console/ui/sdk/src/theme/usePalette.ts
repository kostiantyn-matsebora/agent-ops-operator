import { create } from 'zustand'
import { persist } from 'zustand/middleware'
import { themeCss, type Theme } from './themes'

// Theme selection, beside the colour scheme (useTheme.ts) and the look
// (useLook.ts). The theme in force is resolved in this order:
//
//   1. a `theme` query parameter, for this page load, never stored,
//   2. the viewer's stored choice,
//   3. the install's named default (`Session.defaultTheme`),
//   4. the build's default.
//
// A step naming no registered theme is skipped. The store holds the CHOICE,
// not the resolved theme, so a viewer who chose nothing keeps following the
// install's default when it changes.
//
// The store is named for the palette because `useThemeStore` is the colour
// scheme's, from before themes existed.

export const THEME_STORAGE_KEY = 'agentops-console-palette'

interface PaletteState {
  /** The viewer's stored choice. Absent means they chose nothing. */
  choice?: string
  /** The `theme` query parameter of this page load. Never persisted. */
  forced?: string
  /** A choice in the control: stored, and it ends the URL's override. */
  choose: (id: string) => void
  force: (id: string | undefined) => void
  /** Drops a stored choice this build no longer registers. */
  forget: () => void
}

export const usePaletteStore = create<PaletteState>()(
  persist(
    (set) => ({
      choice: undefined,
      forced: undefined,
      choose: (choice) => set({ choice, forced: undefined }),
      force: (forced) => set({ forced }),
      forget: () => set({ choice: undefined }),
    }),
    {
      name: THEME_STORAGE_KEY,
      version: 1,
      partialize: (s) => ({ choice: s.choice }),
    },
  ),
)

/** The `theme` query parameter, if the URL carries one. */
export function themeFromQuery(search: string): string | undefined {
  return new URLSearchParams(search).get('theme') || undefined
}

/** Reads the page's `theme` query parameter into the store, before first render. */
export function startThemeFromUrl(): void {
  if (typeof window === 'undefined') return
  usePaletteStore.getState().force(themeFromQuery(window.location.search))
}

export type PaletteSource = 'query' | 'stored' | 'install' | 'build'

export interface PaletteInputs {
  query?: string
  stored?: string
  installDefault?: string
  registered: readonly string[]
  buildDefault: string
}

export interface PaletteResolution {
  theme: string
  source: PaletteSource
  /** The stored choice names a theme this build does not register: the caller clears it. */
  staleStored: boolean
}

export function resolvePalette({ query, stored, installDefault, registered, buildDefault }: PaletteInputs): PaletteResolution {
  const known = (id: string | undefined): id is string => !!id && registered.includes(id)
  const staleStored = !!stored && !known(stored)
  if (known(query)) return { theme: query, source: 'query', staleStored }
  if (known(stored)) return { theme: stored, source: 'stored', staleStored }
  if (known(installDefault)) return { theme: installDefault, source: 'install', staleStored }
  return { theme: buildDefault, source: 'build', staleStored }
}

const STYLE_ID = 'ao-theme-tokens'

/**
 * Puts a theme in force on <html>: `data-palette` names it and one <style>
 * carries the values of every registered theme but the build default, whose
 * values are the stylesheet's own (shell/src/theme/theme.css).
 */
export function applyPalette(id: string, themes: readonly Theme[], buildDefault: string): void {
  if (typeof document === 'undefined') return
  document.documentElement.setAttribute('data-palette', id)
  let style = document.getElementById(STYLE_ID)
  if (!style) {
    style = document.createElement('style')
    style.id = STYLE_ID
    document.head.appendChild(style)
  }
  style.textContent = themes.filter((t) => t.id !== buildDefault).map(themeCss).join('')
}
