import { defineManifest } from '@agentops/console-sdk'

// The queues module's manifest: what the shell reads to route, list and gate it.
// `load` is the one door to its pages, and a dynamic import makes them a chunk of
// their own.
export default defineManifest({
  id: 'queues',
  routes: [
    { path: '/queues', page: 'Queues', permission: 'read' },
  ],
  nav: [{ label: 'Queues', to: '/queues', order: 20, icon: 'queues' }],
  permissions: ['read'],
  sdk: '^1.1.0',
  load: () => import('./pages').then((m) => m.default),
})
