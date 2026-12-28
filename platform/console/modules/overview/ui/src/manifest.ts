import { defineManifest } from '@agentops/console-sdk'

// The overview module's manifest: what the shell reads to route, list and gate it.
// `load` is the one door to its pages, and a dynamic import makes them a chunk of
// their own.
export default defineManifest({
  id: 'overview',
  routes: [
    { path: '/overview', page: 'Overview', permission: 'read' },
  ],
  nav: [{ label: 'Overview', to: '/overview', order: 10, icon: 'overview' }],
  permissions: ['read'],
  sdk: '^1.1.0',
  load: () => import('./pages').then((m) => m.default),
})
