import { createContext, type ReactNode, useContext, useEffect, useMemo } from 'react'
import { SDK_VERSION, useModuleList, type Manifest } from '@agentops/console-sdk'
import { useSession } from '@agentops/console-sdk/api/queries'
import { type NavEntry, type Skipped, navOf, resolveModules } from './loader'
import { BUILD_MANIFESTS } from './registry'

// The module registry as the shell's components read it: the modules the
// console backend named and this build can run, with what it skipped.

export interface ModuleHostValue {
  modules: readonly Manifest[]
  skipped: readonly Skipped[]
  /** The navigation entries the session may see. */
  nav: readonly NavEntry[]
  /** The list has been read (or has failed): routes are meaningful. */
  ready: boolean
}

const EMPTY: ModuleHostValue = { modules: [], skipped: [], nav: [], ready: false }

const ModuleHostContext = createContext<ModuleHostValue>(EMPTY)

export function ModuleHostProvider({
  manifests = BUILD_MANIFESTS, sdkVersion = SDK_VERSION, children,
}: Readonly<{ manifests?: readonly Manifest[]; sdkVersion?: string; children: ReactNode }>) {
  const session = useSession()
  // The list is behind the session: asking before login only collects a 401.
  const list = useModuleList(session.data?.authenticated === true)

  const value = useMemo<ModuleHostValue>(() => {
    if (!list.data) return { ...EMPTY, ready: list.isError }
    const { accepted, skipped } = resolveModules({ list: list.data, manifests, sdkVersion, warn: () => undefined })
    return { modules: accepted, skipped, nav: navOf(accepted, session.data), ready: true }
  }, [list.data, list.isError, manifests, sdkVersion, session.data])

  // The browser console is where an operator looks when a module is missing, so
  // each skip is recorded there once per list read — id and reason.
  useEffect(() => {
    for (const s of value.skipped) console.warn(`console module "${s.id}" skipped: ${s.reason}`)
  }, [value.skipped])
  useEffect(() => {
    if (list.isError) console.warn(`console modules: the module list could not be read (${(list.error as Error).message})`)
  }, [list.isError, list.error])

  return <ModuleHostContext.Provider value={value}>{children}</ModuleHostContext.Provider>
}

export function useModuleHost(): ModuleHostValue {
  return useContext(ModuleHostContext)
}

/** The navigation entries the session may see, from the manifests alone. */
export function useModuleNav(): readonly NavEntry[] {
  return useModuleHost().nav
}
