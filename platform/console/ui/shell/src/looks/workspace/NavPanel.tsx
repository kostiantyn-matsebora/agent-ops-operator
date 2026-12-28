import type { ReactElement } from 'react'
import { NavLink } from 'react-router-dom'
import { ConversationScopes, Label } from '../shared/ConversationScopes'
import { useModuleHost } from '../../host/ModuleHost'
import { useConfigKinds } from '@agentops/console-sdk/model/config'
import { Chevron, iconNamed } from '@agentops/console-sdk/ui/icons'
import { EntityIcon } from '@agentops/console-sdk/ui/parts'

// THE NAVIGATION PANEL: the pages, the channel, the conversation scopes with
// their counts, the pipelines and coordinators, and the archive
// (console-workspace-look). Folded, it is a strip of icons — and every count
// stays, as a badge on its icon.

/** The configuration module's own entries: the browser's index and each kind, under its icon. */
function ConfigKinds({ folded, onPicked }: Readonly<{ folded: boolean; onPicked: () => void }>): ReactElement {
  const { data: kinds } = useConfigKinds()
  return (
    <>
      {folded ? null : <h3>Configuration</h3>}
      <ul>
        <li>
          <NavLink
            to="/config"
            className="wk-nv"
            aria-label={folded ? 'All kinds' : undefined}
            title={folded ? 'All kinds' : undefined}
            onClick={onPicked}
          >
            <Label icon="config" label="All kinds" />
          </NavLink>
        </li>
        {(Array.isArray(kinds) ? kinds : []).map((k) => (
          <li key={k.kind}>
            <NavLink
              to={`/config/${k.kind}`}
              className="wk-nv"
              aria-label={folded ? k.title : undefined}
              title={folded ? k.title : undefined}
              onClick={onPicked}
            >
              <span className="lb">
                <EntityIcon kind={k.kind} />
                {!folded && <span>{k.title}</span>}
              </span>
            </NavLink>
          </li>
        ))}
      </ul>
    </>
  )
}

export function NavPanel({
  collapsed, drawer, onToggleCollapsed, onPicked,
}: Readonly<{
  collapsed: boolean
  /** Shown as a drawer: never folded, and it closes once something is picked. */
  drawer: boolean
  onToggleCollapsed: () => void
  onPicked: () => void
}>): ReactElement {
  const { modules, nav } = useModuleHost()
  const folded = collapsed && !drawer
  // The scopes and the kinds are a module's own, so they are present only while it is.
  const has = (id: string) => modules.some((m) => m.id === id)

  return (
    <>
      <div className="wk-sidein">
        {folded ? null : <h3>Pages</h3>}
        <ul>
          {/* What the loaded modules' manifests declare, in their own order. */}
          {nav.map((n) => (
            <li key={`${n.module}:${n.to}`}>
              <NavLink
                to={n.to}
                className="wk-nv"
                aria-label={folded ? n.label : undefined}
                title={folded ? n.label : undefined}
                onClick={onPicked}
              >
                <Label icon={iconNamed(n.icon)} label={n.label} />
              </NavLink>
            </li>
          ))}
        </ul>
        {has('conversations') && <ConversationScopes folded={folded} onPicked={onPicked} />}
        {has('config') && <ConfigKinds folded={folded} onPicked={onPicked} />}
      </div>
      {!drawer && (
        <div className="wk-sidefoot">
          {!folded && <span>Counts are unread conversations, not rows that changed.</span>}
          <button
            type="button"
            className="wk-icon-btn"
            aria-label={folded ? 'Expand the navigation' : 'Collapse the navigation'}
            title={folded ? 'Expand the navigation' : 'Collapse the navigation'}
            aria-expanded={!folded}
            onClick={onToggleCollapsed}
          >
            <Chevron dir={folded ? 'doubleRight' : 'doubleLeft'} />
          </button>
        </div>
      )}
    </>
  )
}
