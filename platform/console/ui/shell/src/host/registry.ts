import type { Manifest } from '@agentops/console-sdk'

// THE BUILD'S MANIFESTS: every module manifest this frontend build holds.
//
// A manifest is deliberately small — its `load` is a dynamic import, so the
// module's pages are a separate chunk — and that makes it safe to read all of
// them here. This glob is the ONE place the shell touches a module's directory,
// by the one convention a module keeps (`modules/<id>/ui/src/manifest.ts`,
// default export). Nothing else in the shell imports, names or knows a module's
// files, and a module's pages are reached only through `manifest.load()`.
//
// A module with no ui/ package is simply absent from this list; the console
// backend listing it is then reported by the loader, not an error here.

const found = import.meta.glob<Manifest>('../../../../modules/*/ui/src/manifest.ts', {
  eager: true,
  import: 'default',
})

export const BUILD_MANIFESTS: readonly Manifest[] = Object.values(found)
