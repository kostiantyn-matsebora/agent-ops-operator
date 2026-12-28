import { defineManifest } from '@agentops/console-sdk'

// The config module's manifest: what the shell reads to route, list and gate it.
// `load` is the one door to its pages, and a dynamic import makes them a chunk of
// their own.
export default defineManifest({
  id: 'config',
  routes: [
    { path: '/config', page: 'Config', permission: 'read' },
    { path: '/config/:kind', page: 'ConfigKind', permission: 'read' },
    { path: '/config/:kind/:name', page: 'ConfigDetail', permission: 'read' },
  ],
  nav: [{ label: 'Configuration', to: '/config', order: 40, icon: 'config' }],
  permissions: ['read'],
  sdk: '^1.1.0',
  load: () => import('./pages').then((m) => m.default),
})
