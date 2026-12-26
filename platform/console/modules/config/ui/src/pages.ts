import type { ModulePages } from '@agentops/console-sdk'
import { ConfigPage } from './Config'
import { ConfigKindPage } from './ConfigKind'
import { ConfigDetailPage } from './ConfigDetail'

// The config module's pages, keyed as the manifest's routes name them.
const pages: ModulePages = {
  Config: ConfigPage,
  ConfigKind: ConfigKindPage,
  ConfigDetail: ConfigDetailPage,
}

export default pages
