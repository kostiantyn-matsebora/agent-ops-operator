import type { ModulePages } from '@agentops/console-sdk'
import { TopologyPage } from './Topology'

// The topology module's pages, keyed as the manifest's routes name them.
const pages: ModulePages = {
  Topology: TopologyPage,
}

export default pages
