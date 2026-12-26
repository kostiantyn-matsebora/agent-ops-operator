import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import type { ConversationSummary } from '@agentops/console-sdk/api/types'
import { useArrivals, useConversationList } from '@agentops/console-sdk/model/conversationList'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { buildTree } from '@agentops/console-sdk/model/tree'
import { DEFAULT_WORKSPACE_LAYOUT, useWorkspaceLayout } from '@agentops/console-sdk/ui/layout'
import { ConversationsPage } from './Conversations'

// The conversations page over a mocked model: a link lands in the workspace
// with the list beside the thread, and at phone width one pane shows at a time.

const conv = (name: string, over: Partial<ConversationSummary> = {}): ConversationSummary => ({
  name, title: `title of ${name}`, phase: 'Idle', runCount: 1, queued: 0, joined: true, errored: false,
  unread: false, ageSeconds: 0, deleting: false, created: '2025-06-11T09:00:00Z', ...over,
})
const ITEMS = [conv('c1'), conv('c2', { presence: true, phase: 'Working' })]
const sent: [string, string][] = []
const latestCommand: Record<string, unknown> = {}
const retried: number[] = []
const dismissed: number[] = []
const calls: [string, unknown][] = []
const mutation = (kind: string) => ({ mutate: (arg: unknown, opts?: { onSuccess?: () => void }) => { calls.push([kind, arg]); opts?.onSuccess?.() }, isPending: false, reset: () => undefined, data: undefined, error: null })
let sessionData: { canWrite: boolean; canCommand: boolean } = { canWrite: true, canCommand: true }

vi.mock('@agentops/console-sdk/model/conversationList', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@agentops/console-sdk/model/conversationList')>()),
  useConversationList: vi.fn(() => {
    const tree = buildTree(ITEMS, true)
    return { data: { items: ITEMS, total: 2 }, isLoading: false, error: null, items: ITEMS, tree, rows: tree, collapsibleNames: [] }
  }),
  useArrivals: vi.fn(() => ({ newNames: new Set(), clear: () => undefined })),
  useInboxScopes: () => ({ general: { scope: { kind: 'general' }, label: 'General feed' }, fixed: [], targets: [], closed: { scope: { kind: 'closed' }, label: 'Closed' } }),
}))
vi.mock('@agentops/console-sdk/model/session', () => ({
  GENERAL_FEED_NAME: 'channel:general',
  useConsoleSession: () => ({ data: sessionData }),
  useGeneralFeed: () => ({ data: { channel: 'console', messages: [] }, isLoading: false }),
}))
vi.mock('../model/actions', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../model/actions')>()),
  useReopen: () => mutation('reopen'),
  useMarkRead: () => mutation('markRead'),
  useMarkUnread: () => mutation('markUnread'),
  useCloseBatch: () => mutation('close'),
  useDeleteBatch: () => mutation('delete'),
  useVocabulary: () => ({ data: { entries: [] } }),
}))
vi.mock('@agentops/console-sdk/model/commands', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@agentops/console-sdk/model/commands')>()),
  useCommands: () => ({ sending: () => false, latest: (name: string) => latestCommand[name], retry: (id: number) => retried.push(id), dismiss: (id: number) => dismissed.push(id), connection: 'connected' }),
}))
vi.mock('@agentops/console-sdk/model/entityIcon', () => ({
  useEntityIcon: () => () => 'aops:agent',
  kindIcon: (kind: string) => `aops:${kind}`,
}))
vi.mock('../model/verbs', () => ({
  sendText: (name: string, text: string) => sent.push([name, text]),
  exitRuntime: (name: string) => sent.push([name, '/exit']),
}))
vi.mock('../model/thread', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../model/thread')>()),
  useThread: (name: string) => {
    const c = ITEMS.find((i) => i.name === name)
    return {
      isLoading: false, error: null, conversation: c, title: c?.title ?? '', isMember: false, isRoot: false,
      messages: [{ id: 'm', thread: 't', kind: 'agent', text: `the answer in ${name}`, at: '2025-06-11T09:01:00Z', source: '' }],
      runs: [], runDetails: new Map(), startedAt: c?.created, canWrite: true, detail: undefined,
    }
  },
  useThreadMembers: () => ({ members: [] }),
}))

function Where() {
  return <span data-testid="where">{useLocation().pathname}</span>
}

const mount = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/conversations" element={<ConversationsPage />} />
        <Route path="/conversations/:name" element={<ConversationsPage />} />
      </Routes>
      <Where />
    </MemoryRouter>,
  )

beforeEach(() => {
  sent.length = 0
  calls.length = 0
  retried.length = 0
  dismissed.length = 0
  for (const k of Object.keys(latestCommand)) delete latestCommand[k]
  localStorage.clear()
  useWorkspaceLayout.setState(DEFAULT_WORKSPACE_LAYOUT)
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1400 })
  sessionData = { canWrite: true, canCommand: true }
})

describe('the conversations page', () => {
  it('lands a link on the thread, with the list beside it and the row marked', () => {
    mount('/conversations/c2')
    const view = screen.getByTestId(TESTID.chatView)
    expect(view).toHaveAttribute('data-view', 'thread')
    expect(within(view).getByRole('heading', { name: 'title of c2' })).toBeInTheDocument()
    expect(screen.getByText('the answer in c2')).toBeInTheDocument()
    expect(screen.getByTestId(testid.row('c1'))).toBeInTheDocument()
    expect(screen.getByTestId(testid.row('c2'))).toHaveAttribute('aria-current', 'true')
  })

  it('opens another conversation in place, never leaving the view', async () => {
    mount('/conversations/c2')
    await userEvent.click(screen.getByTestId(testid.open('c1')))
    expect(screen.getByTestId('where')).toHaveTextContent('/conversations/c1')
    expect(screen.getByText('the answer in c1')).toBeInTheDocument()
    expect(screen.getByTestId(testid.row('c2'))).toBeInTheDocument()
  })

  it('folds the list to icons, and remembers it', async () => {
    mount('/conversations/c1')
    await userEvent.click(screen.getByRole('button', { name: 'Collapse the conversation list' }))
    expect(screen.getByTestId(TESTID.inboxCollapsed)).toHaveClass('collapsed')
    expect(useWorkspaceLayout.getState().listCollapsed).toBe(true)
  })

  it('resizes the list from the keyboard, and remembers the width', async () => {
    mount('/conversations')
    const splitter = screen.getByRole('separator', { name: 'Resize the conversation list' })
    splitter.focus()
    await userEvent.keyboard('{ArrowRight}{ArrowRight}')
    expect(useWorkspaceLayout.getState().listWidth).toBe(DEFAULT_WORKSPACE_LAYOUT.listWidth + 32)
    await userEvent.keyboard('{Home}')
    expect(useWorkspaceLayout.getState().listWidth).toBe(DEFAULT_WORKSPACE_LAYOUT.listWidth)
  })

  it('offers a row\u2019s actions, and Close hands the row to the confirmed batch flow', async () => {
    mount('/conversations')
    await userEvent.click(within(screen.getByTestId(testid.row('c1'))).getByRole('button', { name: /Actions for/ }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Close' }))
    // Nothing is sent: the row is selected and the bar's own dialog confirms.
    expect(sent).toEqual([])
    expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent('1 selected')
    expect(screen.getByTestId(testid.select('c1'))).toBeChecked()
    await userEvent.click(screen.getByTestId(TESTID.closeSelected))
    await userEvent.click(screen.getByTestId('close-confirm'))
    expect(calls).toEqual([['close', { names: ['c1'], includeWorking: false }]])
  })

  it('with no command credential, omits Mark read/unread, Close, Reopen and Delete but keeps navigation (task 6.4)', async () => {
    sessionData = { canWrite: true, canCommand: false }
    ITEMS.push(conv('c3', { phase: 'Closed' }))
    try {
      mount('/conversations')
      await userEvent.click(within(screen.getByTestId(testid.row('c1'))).getByRole('button', { name: /Actions for/ }))
      const open = screen.getAllByRole('menuitem').map((m) => m.textContent)
      expect(open).not.toEqual(expect.arrayContaining(['Mark unread', 'Close']))
      expect(open).toEqual(expect.arrayContaining(['Open in new tab', 'Copy link']))
      await userEvent.keyboard('{Escape}')
      await userEvent.click(within(screen.getByTestId(testid.row('c3'))).getByRole('button', { name: /Actions for/ }))
      const closed = screen.getAllByRole('menuitem').map((m) => m.textContent)
      expect(closed).not.toEqual(expect.arrayContaining(['Reopen', 'Delete']))
    } finally {
      ITEMS.pop()
    }
  })

  it('offers Reopen and Delete on a closed conversation, and neither on an open one', async () => {
    ITEMS.push(conv('c3', { phase: 'Closed' }))
    try {
      mount('/conversations')
      const menu = async (name: string) => {
        await userEvent.click(within(screen.getByTestId(testid.row(name))).getByRole('button', { name: /Actions for/ }))
        return screen.getAllByRole('menuitem').map((m) => m.textContent)
      }
      expect(await menu('c3')).toEqual(expect.arrayContaining(['Reopen', 'Delete']))
      await userEvent.click(screen.getByRole('menuitem', { name: 'Reopen' }))
      expect(calls).toEqual([['reopen', 'c3']])
      expect(await menu('c1')).not.toEqual(expect.arrayContaining(['Reopen']))
    } finally {
      ITEMS.pop()
    }
  })

  it('a member carries no selection control, even while selecting', async () => {
    // console-conversation-tree: "A member SHALL NOT be selectable in this
    // view" — neither the box nor a modifier-click reaches it.
    ITEMS.push(conv('root-3', { coordinator: 'root-3' }), conv('member-3', { causedBy: { parent: 'root-3', entry: 'diagnose' } }))
    try {
      mount('/conversations')
      await userEvent.click(screen.getByRole('button', { name: 'Select' }))
      expect(screen.getByTestId(testid.select('root-3'))).toBeInTheDocument()
      expect(screen.queryByTestId(testid.select('member-3'))).toBeNull()
      expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent('0 selected')
      fireEvent.click(screen.getByTestId(testid.open('member-3')), { ctrlKey: true })
      expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent('0 selected')
    } finally {
      ITEMS.pop()
      ITEMS.pop()
    }
  })

  it('selects rows without opening them, and offers the bulk actions on the selection', async () => {
    mount('/conversations')
    await userEvent.click(screen.getByRole('button', { name: 'Select' }))
    await userEvent.click(screen.getByTestId(testid.open('c1')))
    await userEvent.click(screen.getByTestId(testid.open('c2')))
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/conversations$/)
    expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent('2 selected')
    // A working conversation is only closed once the viewer says so.
    await userEvent.click(screen.getByTestId(TESTID.closeSelected))
    expect(screen.getByTestId('close-working')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('checkbox', { name: /Also close 1 working/ }))
    await userEvent.click(screen.getByTestId('close-confirm'))
    expect(calls).toEqual([['close', { names: ['c1', 'c2'], includeWorking: true }]])
    // The batch ends the mode.
    expect(screen.queryByTestId(TESTID.selectionBar)).toBeNull()
  })

  it('selects every row at once, and clears them again', async () => {
    mount('/conversations')
    expect(screen.queryByRole('button', { name: 'Select all' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Select' }))
    await userEvent.click(screen.getByRole('button', { name: 'Select all' }))
    expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent(`${ITEMS.length} selected`)
    await userEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent('0 selected')
  })

  it('starts a selection from a modifier-click, without opening the row', async () => {
    mount('/conversations')
    fireEvent.click(screen.getByTestId(testid.open('c1')), { ctrlKey: true })
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/conversations$/)
    expect(screen.getByTestId(TESTID.selectionBar)).toHaveTextContent('1 selected')
  })

  it('marks a selection read, and offers delete only when every selected row is closed', async () => {
    mount('/conversations')
    await userEvent.click(screen.getByRole('button', { name: 'Select' }))
    await userEvent.click(screen.getByTestId(testid.open('c1')))
    await userEvent.click(screen.getByTestId(TESTID.markRead))
    expect(calls).toEqual([['markRead', { names: ['c1'] }]])
    expect(screen.queryByTestId(TESTID.selectionBar)).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Select' }))
    await userEvent.click(screen.getByTestId(testid.open('c1')))
    expect(screen.getByTestId(TESTID.deleteSelected)).toBeDisabled()
  })

  it('says a close is in progress on its row, and not on the others', () => {
    latestCommand.c1 = { id: 1, target: 'c1', verb: 'close', state: 'accepted', retryable: false, startedAt: 0 }
    mount('/conversations')
    expect(screen.getByTestId('command-c1')).toHaveTextContent('closing…')
    expect(screen.queryByTestId('command-c2')).toBeNull()
  })

  it('says why a close failed, and offers retry and dismiss', async () => {
    latestCommand.c1 = { id: 7, target: 'c1', verb: 'close', state: 'failed', error: 'manager unreachable', retryable: true, startedAt: 0 }
    mount('/conversations')
    const note = screen.getByTestId('command-c1')
    expect(note).toHaveTextContent('Not closed')
    expect(note).toHaveAttribute('title', 'manager unreachable')
    await userEvent.click(within(note).getByRole('button', { name: 'Retry' }))
    await userEvent.click(within(note).getByRole('button', { name: /Dismiss/ }))
    expect(retried).toEqual([7])
    expect(dismissed).toEqual([7])
  })

  it('offers no retry for a failure that is unsafe to repeat', () => {
    latestCommand.c1 = { id: 8, target: 'c1', verb: 'start', state: 'failed', error: 'x', retryable: false, startedAt: 0 }
    mount('/conversations')
    expect(within(screen.getByTestId('command-c1')).queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('moves between rows with the arrow keys and ends a selection with Escape', async () => {
    mount('/conversations')
    screen.getByTestId(testid.open('c1')).focus()
    await userEvent.keyboard('{ArrowDown}')
    expect(screen.getByTestId(testid.open('c2'))).toHaveFocus()
    await userEvent.keyboard('{ArrowUp}')
    expect(screen.getByTestId(testid.open('c1'))).toHaveFocus()
    await userEvent.click(screen.getByRole('button', { name: 'Select' }))
    screen.getByTestId(testid.open('c1')).focus()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByTestId(TESTID.selectionBar)).toBeNull()
  })

  it('offers no "Show closed" control anywhere', () => {
    mount('/conversations')
    expect(screen.queryByLabelText(/show closed/i)).toBeNull()
    expect(screen.queryByText(/show closed/i)).toBeNull()
  })

  it('hints every conversation was filtered out, naming no "Show closed" control, once the list is empty but the total is not', () => {
    vi.mocked(useConversationList).mockReturnValueOnce({
      data: { items: [], total: 2 }, isLoading: false, error: null, items: [], tree: [], rows: [], collapsibleNames: [],
    } as never)
    mount('/conversations')
    expect(screen.getByText('Every conversation was filtered out.')).toBeInTheDocument()
    expect(screen.queryByText(/show closed/i)).toBeNull()
  })

  it('asks for a conversation where none is open', () => {
    mount('/conversations')
    expect(screen.getByText('Select a conversation')).toBeInTheDocument()
  })

  it('opens the general feed in the thread pane', () => {
    mount('/conversations/channel:general')
    expect(screen.getByRole('heading', { name: 'General feed' })).toBeInTheDocument()
    expect(screen.getByText('No messages on the console thread yet')).toBeInTheDocument()
  })
})

describe('a conversation a signal opens (console-workspace-feedback: "A new conversation is not announced")', () => {
  it('arrives at its sorted position with a brief highlight, and raises no banner, toast or modal', () => {
    // `source` set, no `causedBy`: a root a SignalSource opened, never the
    // viewer's own action — the server lists it first, newest activity first.
    const opened = conv('signal-row', { source: 'cron' })
    ITEMS.unshift(opened)
    try {
      vi.mocked(useArrivals).mockReturnValueOnce({ newNames: new Set(['signal-row']), clear: () => undefined })
      mount('/conversations')
      const rows = document.querySelectorAll('.wk-rows > .wk-row')
      expect(rows[0]).toHaveAttribute('data-testid', testid.row('signal-row'))
      expect(rows[0]).toHaveClass('arrived')
      // Neither existing row shares the emphasis: it is the arrival's alone.
      expect(rows[1]).not.toHaveClass('arrived')
      expect(rows[2]).not.toHaveClass('arrived')
      expect(screen.queryByTestId(TESTID.toast)).toBeNull()
      expect(screen.queryByRole('dialog')).toBeNull()
      expect(screen.queryByRole('alertdialog')).toBeNull()
      expect(screen.queryByRole('alert')).toBeNull()
    } finally {
      ITEMS.shift()
    }
  })
})

describe('at phone width', () => {
  beforeEach(() => Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 }))

  it('shows one pane at a time, the thread with a way back to the list', async () => {
    mount('/conversations/c1')
    expect(screen.getByTestId(TESTID.chatView)).toHaveAttribute('data-view', 'thread')
    await userEvent.click(screen.getByRole('button', { name: 'Back to the list' }))
    expect(screen.getByTestId('where')).toHaveTextContent(/^\/conversations$/)
    expect(screen.getByTestId(TESTID.chatView)).toHaveAttribute('data-view', 'list')
  })

  it('never folds the list, where it is the only pane', () => {
    useWorkspaceLayout.setState({ listCollapsed: true })
    mount('/conversations')
    expect(screen.getByTestId(TESTID.inbox)).not.toHaveClass('collapsed')
  })
})
