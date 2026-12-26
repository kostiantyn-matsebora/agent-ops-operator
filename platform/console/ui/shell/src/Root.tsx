import { type ComponentType, type LazyExoticComponent, Suspense, lazy, useEffect, useLayoutEffect, useMemo } from 'react'
import { useSession } from '@agentops/console-sdk/api/queries'
import { ModuleHostProvider } from './host/ModuleHost'
import { BUILD_DEFAULT_LOOK, LOOKS, type LookEntry } from './looks/registry'
import {
  BUILD_DEFAULT_THEME, LookContext, PaletteContext, THEMES, applyLook, applyPalette, resolveLook, resolvePalette,
  useLookStore, usePaletteStore, type Theme,
} from '@agentops/console-sdk'

// The root: resolves the look in force and mounts it, loaded lazily so a
// viewer downloads only that look.

const shells = new WeakMap<LookEntry, LazyExoticComponent<ComponentType>>()

/** One lazy component per entry, so a re-render never re-imports a look. */
function shellOf(entry: LookEntry): LazyExoticComponent<ComponentType> {
  let shell = shells.get(entry)
  if (!shell) {
    shell = lazy(() => entry.load().then((m) => ({ default: m.Shell })))
    shells.set(entry, shell)
  }
  return shell
}

export function Root({
  looks = LOOKS,
  buildDefault = BUILD_DEFAULT_LOOK,
  themes = THEMES,
  buildDefaultTheme = BUILD_DEFAULT_THEME,
}: Readonly<{ looks?: readonly LookEntry[]; buildDefault?: string; themes?: readonly Theme[]; buildDefaultTheme?: string }>) {
  const choice = useLookStore((s) => s.choice)
  const forced = useLookStore((s) => s.forced)
  const session = useSession()

  const registered = looks.map((l) => l.id)
  const resolution = resolveLook({
    query: forced,
    stored: choice,
    installDefault: session.data?.defaultLook,
    registered,
    buildDefault,
  })
  // With neither the URL nor the viewer naming a look, the install's default
  // decides, and it arrives with the session. Deciding before it would load
  // the build default's look only to swap it out.
  const waiting =
    session.isLoading && !registered.includes(forced ?? '') && !registered.includes(choice ?? '')

  // The theme resolves apart from the look and never waits: it is values, not
  // a download, so the install's default simply re-resolves when the session lands.
  const themeChoice = usePaletteStore((s) => s.choice)
  const themeForced = usePaletteStore((s) => s.forced)
  const palette = resolvePalette({
    query: themeForced,
    stored: themeChoice,
    installDefault: session.data?.defaultTheme,
    registered: themes.map((t) => t.id),
    buildDefault: buildDefaultTheme,
  })

  useEffect(() => {
    if (palette.staleStored) usePaletteStore.getState().forget()
  }, [palette.staleStored])

  useLayoutEffect(() => {
    applyPalette(palette.theme, themes, buildDefaultTheme)
  }, [palette.theme, themes, buildDefaultTheme])

  const paletteContext = useMemo(() => ({ active: palette.theme, themes }), [palette.theme, themes])

  useEffect(() => {
    if (resolution.staleStored) useLookStore.getState().forget()
  }, [resolution.staleStored])

  useLayoutEffect(() => {
    if (!waiting) applyLook(resolution.look)
  }, [waiting, resolution.look])

  const context = useMemo(() => ({ active: resolution.look, looks }), [resolution.look, looks])

  if (waiting) return null
  const entry = looks.find((l) => l.id === resolution.look)
  if (!entry) return null
  const Shell = shellOf(entry)

  return (
    <LookContext.Provider value={context}>
      <PaletteContext.Provider value={paletteContext}>
        <ModuleHostProvider>
          <Suspense fallback={null}>
            <Shell />
          </Suspense>
        </ModuleHostProvider>
      </PaletteContext.Provider>
    </LookContext.Provider>
  )
}
