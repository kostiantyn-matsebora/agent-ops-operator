import type { ModulePages } from '@agentops/console-sdk'
import { OverviewPage } from './Overview'

// The overview module's pages, keyed as the manifest's routes name them.
const pages: ModulePages = {
  Overview: OverviewPage,
}

export default pages
