import type { ModulePages } from '@agentops/console-sdk'
import { ConversationsPage } from './conversations/Conversations'

// The conversations module's pages, keyed as the manifest's routes name them.
const pages: ModulePages = {
  Conversations: ConversationsPage,
}

export default pages
