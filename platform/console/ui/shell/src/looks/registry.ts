import type { ComponentType } from 'react'

// The registry of looks.
//
// A look is the console's presentation: markup, styling, motion and layout
// over the one behaviour layer. "Theme" keeps its narrower meaning here —
// light, dark or automatic (theme/useTheme.ts) — and the two choices combine.
//
// Adding a look is a folder under looks/ and one entry below. Nothing else
// names a look, so the switcher, the resolution order and the lazy loading
// pick a new entry up with no other source change.

/** What a look's folder exports from its index: its shell. Pages are the modules'. */
export interface LookModule {
  /** Renders the look's header and navigation, and mounts the routes the modules' manifests declare. */
  Shell: ComponentType
}

export interface LookEntry {
  id: string
  /** What the look switcher shows. */
  label: string
  /**
   * A dynamic import, so a viewer downloads only the look in force. Called
   * only for the active look.
   */
  load: () => Promise<LookModule>
}

export const LOOKS: readonly LookEntry[] = [
  { id: 'classic', label: 'Classic', load: () => import('./classic') },
  { id: 'workspace', label: 'Workspace', load: () => import('./workspace') },
]

/**
 * The look for a viewer who chose none, on an install that named none.
 * `workspace` since task 7.4 (design D12) — `classic` stays reachable by
 * naming it as the install or stored choice.
 */
export const BUILD_DEFAULT_LOOK = 'workspace'
