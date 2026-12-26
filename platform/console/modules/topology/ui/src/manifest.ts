import { defineManifest } from '@agentops/console-sdk'

// The topology module's manifest: what the shell reads to route, list and gate it.
// `load` is the one door to its pages, and a dynamic import makes them a chunk of
// their own.
export default defineManifest({
  id: 'topology',
  routes: [
    { path: '/topology', page: 'Topology', permission: 'read' },
  ],
  nav: [{ label: 'Topology', to: '/topology', order: 30, icon: 'topology' }],
  permissions: ['read'],
  sdk: '^1.1.0',
  load: () => import('./pages').then((m) => m.default),
})
