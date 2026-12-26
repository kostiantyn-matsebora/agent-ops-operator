import { defineManifest } from '@agentops/console-sdk'

// The conversations module's manifest: what the shell reads to route, list and gate it.
// `load` is the one door to its pages, and a dynamic import makes them a chunk of
// their own.
export default defineManifest({
  id: 'conversations',
  routes: [
    { path: '/conversations', page: 'Conversations', permission: 'read' },
    { path: '/conversations/:name', page: 'Conversations', permission: 'read' },
  ],
  nav: [{ label: 'Conversations', to: '/conversations', order: 50, icon: 'all' }],
  permissions: ['read', 'write'],
  sdk: '^1.1.0',
  load: () => import('./pages').then((m) => m.default),
})
