import { Component, type ComponentType, type ReactNode, Suspense, lazy, useState } from 'react'
import { Route } from 'react-router-dom'
import type { Manifest, Session } from '@agentops/console-sdk'
import { type MountedRoute, pagesOf, routesOf } from './loader'

// A module's route, mounted under the SHELL's router (rule d). Each page is a
// lazy component whose only source is the manifest's `load`, so a module's
// chunk is fetched when its route is first opened and never before.

const pages = new WeakMap<Manifest, Map<string, ComponentType>>()

/** One lazy component per (module, page, attempt), so a re-render never
 * re-loads, but a retry builds a FRESH lazy: React.lazy keeps a rejected load
 * forever, so reusing it would re-throw the same error without refetching. */
function pageOf(manifest: Manifest, key: string, attempt: number): ComponentType {
  let byKey = pages.get(manifest)
  if (!byKey) pages.set(manifest, (byKey = new Map()))
  const cacheKey = `${key}#${attempt}`
  let page = byKey.get(cacheKey)
  if (!page) {
    page = lazy(async () => {
      const loaded = await pagesOf(manifest)
      const Page = loaded[key]
      if (!Page) throw new Error(`the module does not provide the page "${key}"`)
      return { default: Page }
    })
    byKey.set(cacheKey, page)
  }
  return page
}

/** A module that fails to load, or throws, fails ALONE, naming itself. */
export class ModuleBoundary extends Component<
  { module: string; children: ReactNode; onRetry?: () => void },
  { error?: Error }
> {
  state: { error?: Error } = {}

  static getDerivedStateFromError(error: Error) {
    return { error }
  }

  componentDidUpdate(prev: { module: string }) {
    if (prev.module !== this.props.module && this.state.error) this.setState({ error: undefined })
  }

  render() {
    if (this.state.error) {
      return (
        <main className="wk-pane wk-page" data-module={this.props.module}>
          <div className="wk-alert bad" role="alert">
            <b>The {this.props.module} module failed to load.</b> {this.state.error.message}{' '}
            <button
              type="button"
              className="wk-btn link"
              onClick={() => {
                this.props.onRetry?.()
                this.setState({ error: undefined })
              }}
            >
              Try again
            </button>
          </div>
        </main>
      )
    }
    return this.props.children
  }
}

function Mounted({ route }: Readonly<{ route: MountedRoute }>) {
  const [attempt, setAttempt] = useState(0)
  const Page = pageOf(route.module, route.page, attempt)
  return (
    <ModuleBoundary module={route.module.id} onRetry={() => setAttempt((n) => n + 1)}>
      <Suspense fallback={null}>
        <Page />
      </Suspense>
    </ModuleBoundary>
  )
}

/**
 * The `<Route>` elements of every module route the session may reach, to be
 * placed inside the shell's `<Routes>`. From the manifests alone: a page a
 * manifest does not declare has no route.
 */
export function moduleRouteElements(modules: readonly Manifest[], session: Pick<Session, 'authenticated' | 'canWrite'> | undefined) {
  return routesOf(modules, session).map((r) => (
    <Route key={`${r.module.id}:${r.path}`} path={r.path} element={<Mounted route={r} />} />
  ))
}
