import { satisfies, type Manifest, type ManifestNav, type ManifestRoute, type ModuleList, type Permission, type Session } from '@agentops/console-sdk'

// THE MODULE LOADER (design D6). Pure: it decides which modules the shell runs
// and says why it skipped the others. It reads the list the console backend
// served and the manifests this build holds, and it touches a module's code in
// exactly one place — `Manifest.load()`, called by `pagesOf`.

export interface Skipped {
  id: string
  reason: string
}

export interface Resolution {
  /** Listed, present in this build and compatible, in the list's order. */
  accepted: Manifest[]
  skipped: Skipped[]
}

/**
 * The modules to run. A module is accepted only when the list NAMES it AND this
 * build holds its manifest AND its SDK range admits the shell's SDK. A manifest
 * the list omits is not looked at again — its `load` is never called, so its
 * chunk is never fetched. A listed module that cannot run is skipped, named,
 * with the reason, through `warn`; the shell keeps running.
 */
export function resolveModules({
  list, manifests, sdkVersion, warn = defaultWarn,
}: Readonly<{
  list: ModuleList
  manifests: readonly Manifest[]
  sdkVersion: string
  warn?: (message: string) => void
}>): Resolution {
  const byId = new Map(manifests.map((m) => [m.id, m]))
  const accepted: Manifest[] = []
  const skipped: Skipped[] = []
  const skip = (id: string, reason: string) => {
    skipped.push({ id, reason })
    warn(`console module "${id}" skipped: ${reason}`)
  }
  for (const info of list.modules) {
    const manifest = byId.get(info.id)
    if (!manifest) {
      skip(info.id, 'the console backend lists it but this frontend build has no manifest for it')
    } else if (!satisfies(sdkVersion, manifest.sdk)) {
      skip(info.id, `module ${info.id} needs SDK ${manifest.sdk} but the shell provides ${sdkVersion}`)
    } else {
      accepted.push(manifest)
    }
  }
  return { accepted, skipped }
}

function defaultWarn(message: string) {
  console.warn(message)
}

/** Whether the session holds a permission. `write` is the session's own gate, never inferred. */
export function can(session: Pick<Session, 'authenticated' | 'canWrite'> | undefined, permission: Permission): boolean {
  if (!session?.authenticated) return false
  return permission === 'write' ? session.canWrite : true
}

/** A route the shell mounts: the manifest's declaration, with its owner. */
export interface MountedRoute extends ManifestRoute {
  module: Manifest
}

/** Every route the session may reach, from the manifests alone. */
export function routesOf(modules: readonly Manifest[], session: Parameters<typeof can>[0]): MountedRoute[] {
  return modules.flatMap((module) =>
    module.routes.filter((r) => can(session, r.permission)).map((r) => ({ ...r, module })),
  )
}

export interface NavEntry extends ManifestNav {
  module: string
}

/** The navigation: each module's entries the session may see, by `order`, ties in list order. */
export function navOf(modules: readonly Manifest[], session: Parameters<typeof can>[0]): NavEntry[] {
  return modules
    .flatMap((m) => m.nav.filter((n) => can(session, n.permission ?? 'read')).map((n) => ({ ...n, module: m.id })))
    .map((n, i) => ({ n, i }))
    .sort((a, b) => a.n.order - b.n.order || a.i - b.i)
    .map(({ n }) => n)
}

/** The ONLY call into a module: its manifest's `load`. */
export function pagesOf(manifest: Manifest) {
  return manifest.load()
}
