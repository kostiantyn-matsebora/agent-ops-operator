import type { ReactElement } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { sameScope, scopeKey, useInboxScopes, type Scope, type ScopeEntry } from '@agentops/console-sdk/model/conversationList'
import { GENERAL_FEED_NAME } from '@agentops/console-sdk/model/session'
import { testid } from '@agentops/console-sdk/model/testids'
import { Icon, type IconName } from '@agentops/console-sdk/ui/icons'
import { useWorkspaceScope } from '@agentops/console-sdk/ui/layout'

// The conversation scopes a navigation carries — the channel, Open/Working/Mine/Errored with
// their counts, the pipelines and coordinators, Closed — shared by the workspace's navigation
// panel and the classic sidebar, since both let a viewer pick what the conversations list shows.

const SCOPE_ICON: Record<Scope['kind'], IconName> = {
  open: 'all',
  working: 'working',
  mine: 'mine',
  errored: 'errored',
  pipeline: 'pipeline',
  coordinator: 'pipeline',
  closed: 'archive',
  general: 'hash',
}

export function Label({ icon, label }: Readonly<{ icon: IconName; label: string }>) {
  return (
    <span className="lb">
      <Icon name={icon} />
      <span>{label}</span>
    </span>
  )
}

export function ConversationScopes({ folded, onPicked }: Readonly<{ folded: boolean; onPicked: () => void }>): ReactElement {
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const scope = useWorkspaceScope((s) => s.scope)
  const setScope = useWorkspaceScope((s) => s.setScope)
  const { general, fixed, targets, closed } = useInboxScopes()
  const onConversations = pathname.startsWith('/conversations')
  const onFeed = pathname === `/conversations/${GENERAL_FEED_NAME}` || pathname === `/conversations/${encodeURIComponent(GENERAL_FEED_NAME)}`

  const heading = (text: string) => (folded ? null : <h3>{text}</h3>)

  const pick = (s: Scope) => {
    if (s.kind === 'general') {
      void navigate(`/conversations/${GENERAL_FEED_NAME}`)
    } else {
      setScope(s)
      if (!onConversations || onFeed) void navigate('/conversations')
    }
    onPicked()
  }

  const scopeButton = (e: ScopeEntry) => {
    const active = e.scope.kind === 'general' ? onFeed : onConversations && !onFeed && sameScope(scope, e.scope)
    const label = e.label
    return (
      <li key={scopeKey(e.scope)}>
        <button
          type="button"
          className="wk-nv"
          aria-pressed={active}
          aria-label={folded ? `${label}${e.count ? `, ${e.count}` : ''}` : undefined}
          title={folded ? label : undefined}
          data-testid={testid.scope(label)}
          onClick={() => pick(e.scope)}
        >
          <Label icon={SCOPE_ICON[e.scope.kind]} label={label} />
          {e.count !== undefined && (!folded || e.count > 0) && <b className="wk-num">{e.count}</b>}
        </button>
      </li>
    )
  }

  return (
    <>
      {heading('Channel')}
      <ul>{scopeButton(general)}</ul>
      {heading('Conversations')}
      <ul>{fixed.map(scopeButton)}</ul>
      {targets.length > 0 && heading('Pipelines & coordinators')}
      {targets.length > 0 && <ul>{targets.map(scopeButton)}</ul>}
      {heading('Closed')}
      <ul>{scopeButton(closed)}</ul>
    </>
  )
}

