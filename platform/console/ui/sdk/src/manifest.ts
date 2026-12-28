import type { ComponentType } from 'react'

// THE MODULE MANIFEST (console-modules). A module's UI component exports one;
// the shell reads routes, navigation and permissions from it alone, and obtains
// the module's pages only by calling `load`.

/** `read` always; `write` only where writes are enabled and an identity resolved. */
export type Permission = 'read' | 'write'

export interface ManifestRoute {
  /** A path under the shell's router, `:param` segments allowed. */
  path: string
  /** A key of the object `load` returns. */
  page: string
  /** What the session must hold to reach it. The backend refuses it regardless. */
  permission: Permission
}

export interface ManifestNav {
  label: string
  /** A route path, with no params. */
  to: string
  /** Ascending; ties keep the module list's order. */
  order: number
  /** A glyph of the SDK's icon set (`ui/icons`) for a look that draws one. Unknown or absent: a generic mark. */
  icon?: string
  /** Hidden unless the session holds it. Defaults to `read`. */
  permission?: Permission
}

/** The module's pages, each a route's whole content. */
export type ModulePages = Readonly<Record<string, ComponentType>>

export interface Manifest {
  /** Unique, and equal to the module's backend registration. */
  id: string
  routes: readonly ManifestRoute[]
  nav: readonly ManifestNav[]
  /** Every permission the module's routes use. */
  permissions: readonly Permission[]
  /** The range of SDK versions the module supports, e.g. `^1.0.0`. */
  sdk: string
  /**
   * Returns the module's pages. TODAY a dynamic import, so each module is a lazy
   * chunk; a later change may fetch it from another origin by changing this
   * function alone.
   */
  load: () => Promise<ModulePages>
}

/** One entry of `GET /api/modules`. */
export interface ModuleInfo {
  id: string
  version: string
  sdk: string
  permissions: readonly Permission[]
}

/** The body of `GET /api/modules`. */
export interface ModuleList {
  /** The SDK version the console backend was built against. */
  sdk: string
  modules: readonly ModuleInfo[]
}

/** Typed identity function: a manifest file reads `export default defineManifest({...})`. */
export function defineManifest(m: Manifest): Manifest {
  return m
}
