import type {
  VocabularyResponse, ChannelFeed, ChartResponse, CloseRequest, CloseResponse,
  DeleteResponse, ConversationDetail, ConversationGraph,
  ConversationPage, Detail, Finding, KindInfo, InventoryRow, MarkReadRequest,
  MarkReadResponse, Overview, ActivityResponse, Queues, SourcesResponse, TopologyResponse,
} from './types'
import { ApiError, core, request } from '@agentops/console-sdk'

export { ApiError }

export const api = {
  // The shell's own routes live in the SDK, beside the module clients.
  session: core.session,
  login: core.login,
  logout: core.logout,

  overview: () => request<Overview>('/api/overview/summary'),
  queues: () => request<Queues>('/api/queues/summary'),

  kinds: () => request<KindInfo[]>('/api/config/kinds'),
  inventory: (kind: string) => request<InventoryRow[]>(`/api/config/${kind}`),
  detail: (kind: string, name: string) => request<Detail>(`/api/config/${kind}/${name}`),
  findings: () => request<Finding[]>('/api/config/findings'),

  topology: (windowSeconds: number) =>
    request<TopologyResponse>(`/api/topology/graph?windowSeconds=${windowSeconds}`),

  // Everything the console holds, oldest first: what a replay can reach.
  activity: (limit = 5000) => request<ActivityResponse>(`/api/topology/activity?limit=${limit}`),

  conversations: (params: URLSearchParams) =>
    request<ConversationPage>(`/api/conversations/?${params.toString()}`),
  conversation: (name: string) => request<ConversationDetail>(`/api/conversations/${name}`),
  conversationGraph: (name: string) =>
    request<ConversationGraph>(`/api/conversations/${name}/graph`),

  sources: () => request<SourcesResponse>('/api/conversations/sources'),
  // The channel's general feed — thread-less sends, mirroring Telegram's
  // general topic (B1, UI half).
  channelFeed: () => request<ChannelFeed>('/api/conversations/channel-feed'),
  vocabulary: () => request<VocabularyResponse>('/api/conversations/vocabulary'),
  start: (task: string, source?: string) =>
    request<{ source: string; note: string }>('/api/conversations/start', {
      method: 'POST',
      body: JSON.stringify({ task, source }),
    }),
  // ONE request for the whole batch: the write gate, the identity and the cap
  // then live server-side rather than in the browser, and the manager's inbound
  // path never sees fifty unordered posts.
  closeConversations: (req: CloseRequest) =>
    request<CloseResponse>('/api/conversations/close', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  // Names only: the server reads each conversation's own watermark, so the
  // browser cannot report having seen activity it never rendered.
  markRead: (req: MarkReadRequest) =>
    request<MarkReadResponse>('/api/conversations/read', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  // Same shape as markRead — a reader-scoped REWIND rather than an advance
  // (design D-E). The server refuses it with no reader resolved.
  markUnread: (req: MarkReadRequest) =>
    request<MarkReadResponse>('/api/conversations/unread', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  deleteConversations: (req: CloseRequest) =>
    request<DeleteResponse>('/api/conversations/delete', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  // Per conversation, never a batch: a reopen re-materialises threads on every
  // bound channel, which is a decision rather than a bulk operation.
  reopenConversation: (name: string) =>
    request<{ outcome: string; name: string }>(`/api/conversations/${name}/reopen`, {
      method: 'POST',
    }),
  send: (name: string, text: string) =>
    request<unknown>(`/api/conversations/${name}/messages`, {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),

  charts: () => request<{ available: boolean; charts: string[] }>('/api/overview/charts'),
  chart: (name: string, windowSeconds: number) =>
    request<ChartResponse>(`/api/overview/charts/${name}?windowSeconds=${windowSeconds}`),
}
