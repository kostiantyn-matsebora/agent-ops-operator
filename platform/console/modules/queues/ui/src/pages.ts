import type { ModulePages } from '@agentops/console-sdk'
import { QueuesPage } from './Queues'

// The queues module's pages, keyed as the manifest's routes name them.
const pages: ModulePages = {
  Queues: QueuesPage,
}

export default pages
