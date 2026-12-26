import { Component, type ReactNode, useEffect, useState } from 'react'
import { NavLink, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import {
  Alert, Badge, Button, Nav, NavExpandable, NavItem, NavList, Masthead, MastheadBrand, MastheadContent,
  MastheadMain, MastheadToggle, Page, PageSidebar, PageSidebarBody, PageToggleButton, Label, Popover,
  Toolbar, ToolbarContent, ToolbarGroup, ToolbarItem, PageSection,
} from '@patternfly/react-core'
import {
  AngleDoubleLeftIcon, AngleDoubleRightIcon, BarsIcon, CogIcon, CommentsIcon, ListIcon, TachometerAltIcon,
  TopologyIcon,
} from '@patternfly/react-icons'
import globalBreakpointXl from '@patternfly/react-tokens/dist/esm/t_global_breakpoint_xl'
import { useInboxCounts, useLiveStream, useSession } from '@agentops/console-sdk/api/queries'
import { signOut } from '@agentops/console-sdk/model/session'
import { useConfigKinds } from '@agentops/console-sdk/model/config'
import { TESTID } from '@agentops/console-sdk/model/testids'
import { Logo } from '../../components/Logo'
import { Empty, Loading } from './components/States'
import { ThemeSwitcher } from './components/ThemeSwitcher'
import { EntityIcon } from './components/Entity'
import { LookSwitcher } from '../shared/LookSwitcher'
import { ThemeSelect } from '../shared/ThemeSelect'
import { useShell } from '../../shell'
import '../shared/wk.css'
import './classic.css'
import { ConversationScopes } from '../shared/ConversationScopes'
import { useModuleHost } from '../../host/ModuleHost'
import { moduleRouteElements } from '../../host/ModuleRoute'
import { LoginPage } from './pages/Login'

/**
 * An error boundary per route. A large graph or a malformed object must degrade
 * to one broken panel, not a blank console — the operator is here BECAUSE
 * something is wrong, and this is the worst possible moment to show nothing.
 */
class Boundary extends Component<{ children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {}

  static getDerivedStateFromError(error: Error) {
    return { error }
  }

  render() {
    if (this.state.error) {
      return (
        <PageSection>
          <Alert variant="danger" isInline title="This view failed to render">
            {this.state.error.message}
            <div>
              <Button variant="link" isInline onClick={() => this.setState({ error: undefined })}>
                Try again
              </Button>
            </div>
          </Alert>
        </PageSection>
      )
    }
    return this.props.children
  }
}

/** The glyph for a manifest's `nav.icon`; an unknown one is the plain list mark. */
const NAV_ICON: Record<string, ReactNode> = {
  overview: <TachometerAltIcon />,
  queues: <ListIcon />,
  topology: <TopologyIcon />,
  config: <CogIcon />,
  all: <CommentsIcon />,
}

/**
 * Configuration's own sublist — each of the thirteen kinds, under the
 * existing single Configuration entry, each wearing its kind icon
 * (console-entity-icons: "Navigation | each kind under Configuration").
 * Folded (icon-only) width has no room for a sub-list at all, so it stays
 * the plain single link there, same as before this change.
 */
function ConfigNav({ navCollapsed }: Readonly<{ navCollapsed: boolean }>) {
  const location = useLocation()
  const active = location.pathname.startsWith('/config')
  const { data: kinds } = useConfigKinds()
  const [expanded, setExpanded] = useState(active)
  // A direct link into one kind (bookmark, reload) should land expanded, not
  // folded with the active kind hidden a click away.
  useEffect(() => {
    if (active) setExpanded(true)
  }, [active])

  if (navCollapsed) {
    return (
      <NavItem isActive={active}>
        <NavLink to="/config" aria-label="Configuration" title="Configuration">
          <span className="pf-v6-c-nav__link-icon" aria-hidden="true"><CogIcon /></span>
        </NavLink>
      </NavItem>
    )
  }

  return (
    <NavExpandable
      title="Configuration"
      isActive={active}
      isExpanded={expanded}
      onExpand={(_e, val) => setExpanded(val)}
    >
      <NavItem isActive={location.pathname === '/config'}>
        <NavLink to="/config">All kinds</NavLink>
      </NavItem>
      {(Array.isArray(kinds) ? kinds : []).map((k) => (
        <NavItem key={k.kind} isActive={location.pathname.startsWith(`/config/${k.kind}`)}>
          <NavLink to={`/config/${k.kind}`}>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <EntityIcon kind={k.kind} />
              {k.title}
            </span>
          </NavLink>
        </NavItem>
      ))}
    </NavExpandable>
  )
}

export function App() {
  const session = useSession()
  const connected = useLiveStream()
  // The badge is the count-only form of the list query, computed server-side
  // before any filter — the same number Open's own row shows, since no scope
  // offers a "show closed" control any more (console-chat-layout: "Closed
  // conversations are reached through Closed only").
  const unread = useInboxCounts()
  const location = useLocation()
  const navigate = useNavigate()
  const host = useModuleHost()
  // Mirrors PatternFly's OWN mobile breakpoint (`Page`'s `isMobile()`), since
  // `onPageResize` fires only on an actual resize EVENT, never at mount — an
  // initial `true` here left the nav sidebar open and `pf-m-expanded` on a
  // page loaded directly at a narrow width, overlapping the content and
  // intercepting its clicks (measured live at 375px: a button behind it was
  // unclickable until the window was first resized).
  const isMobileWidth = () =>
    typeof window !== 'undefined' && window.innerWidth < Number.parseInt(globalBreakpointXl.value, 10) * 16
  const [navOpen, setNavOpen] = useState(() => !isMobileWidth())
  // Folded to its icons, and kept so across reloads: a wide view, the
  // topology first of all, is what the width is wanted for, and a choice made
  // for it should not need making again on every visit.
  const navCollapsed = useShell((s) => s.navCollapsed)
  const toggleNav = () => useShell.getState().setNavCollapsed(!navCollapsed)

  if (session.isLoading) return <Loading />
  // A console that authenticates nobody itself reports every request as
  // authenticated, so this branch is never taken there — which is the point: a
  // login form that accepts no token is a dead end that reads as a broken
  // install.
  if (!session.data?.authenticated) {
    return <LoginPage configured={session.data?.configured ?? false} onLogin={() => session.refetch()} />
  }

  const masthead = (
    <Masthead>
      <MastheadMain>
        {/* Hidden by PatternFly's own CSS above the mobile breakpoint, same as
            the `Page`'s built-in example — the nav is reached by clicking it
            and nothing else at a width this narrow, now that it no longer
            opens itself. */}
        <MastheadToggle>
          <PageToggleButton
            id="nav-toggle"
            variant="plain"
            aria-label="Conversations and other sections"
            isSidebarOpen={navOpen}
            onSidebarToggle={() => setNavOpen((v) => !v)}
            icon={<BarsIcon />}
          />
        </MastheadToggle>
        <MastheadBrand>
          {/* Inline SVG, not <Brand src="">: an empty src renders the browser's
              broken-image glyph, which is exactly what the masthead was showing. */}
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
            <Logo />
            {/* Folded, the masthead's brand column is as narrow as the icon
                strip under it, so the name would spill under the toolbar.
                The mark alone stands for it then, as the icons stand for the
                links. */}
            {!navCollapsed && <span style={{ fontWeight: 600 }}>agent-ops console</span>}
          </span>
        </MastheadBrand>
      </MastheadMain>
      <MastheadContent>
        {/* `Toolbar`'s own `nowrap` is deliberate PatternFly chrome — it
            expects an overflow MENU via each `ToolbarItem`'s `visibility`
            prop, never a second line — but this bar carries no item that is
            safe to simply hide (every one states a fact the identity label,
            the live/read-only state, the theme). Wrapping onto a second line
            keeps all of it reachable at a phone width instead (measured
            live at 375px: the bar ran the page 254px past the viewport,
            unscrollable, before this). */}
        <Toolbar isStatic isFullHeight style={{ flexWrap: 'wrap', rowGap: 8 }}>
          <ToolbarContent style={{ flexWrap: 'wrap', rowGap: 8 }}>
            {/* Starting work is a GLOBAL action — you decide to ask an agent
                something while looking at whatever made you want to. Living in
                the masthead means it is one click from every page instead of
                only from the two that happened to render it. */}
            <ToolbarItem style={{ alignSelf: 'center' }}>
              {session.data.canOriginate && host.modules.some((m) => m.id === 'conversations') && (
                <Button variant="primary" style={{ whiteSpace: 'nowrap', height: 'fit-content' }} data-testid={TESTID.newConversation} onClick={() => void navigate('/conversations?new=1')}>
                  New conversation
                </Button>
              )}
            </ToolbarItem>

            <ToolbarGroup align={{ default: 'alignEnd' }} style={{ flexWrap: 'wrap', rowGap: 8 }}>
              <ToolbarItem>
                {/* A stream that is down and a system that is idle look
                    identical on a graph. Saying which is the difference between
                    a stale console and a wrong one. */}
                <Label
                  status={connected ? 'success' : 'warning'}
                  data-testid={TESTID.connection}
                  data-state={connected ? 'connected' : 'disconnected'}
                >
                  {connected ? 'live' : 'stream disconnected'}
                </Label>
              </ToolbarItem>
              {!session.data.writeEnabled && (
                <ToolbarItem>
                  <Label color="grey">read-only</Label>
                </ToolbarItem>
              )}
              <ToolbarItem>
                {/* WHO the console thinks you are. Under external
                    authentication an unresolved identity is not cosmetic — it
                    is the reason writes are refused — so it says "unknown" and
                    explains itself instead of quietly reading "token". */}
                {session.data.identity ? (
                  <Label color="blue">{session.data.identity}</Label>
                ) : (
                  <Popover
                    headerContent="Nobody said who you are"
                    bodyContent={
                      <>
                        {session.data.externalAuthenticator || 'A proxy'} authenticated this
                        request, but forwarded no identity header, so there is nothing to record a
                        write against. Reads work; writes are refused. Configure it to forward
                        X-Forwarded-Email or X-Auth-Request-User.
                      </>
                    }
                  >
                    <Label color="orange" isCompact>
                      unknown
                    </Label>
                  </Popover>
                )}
              </ToolbarItem>
              <ToolbarItem>
                <LookSwitcher />
              </ToolbarItem>
              <ToolbarItem>
                <ThemeSelect />
              </ToolbarItem>
              <ToolbarItem>
                <ThemeSwitcher />
              </ToolbarItem>
              {/* No sign-out where there is no session to end: with
                  authentication in front of the console, the button would clear
                  a cookie that authorized nothing and leave you signed in. */}
              {session.data.authMode !== 'external' && (
                <ToolbarItem>
                  <Button
                    variant="secondary"
                    onClick={() => {
                      void signOut().then(() => session.refetch())
                    }}
                  >
                    Sign out
                  </Button>
                </ToolbarItem>
              )}
            </ToolbarGroup>
          </ToolbarContent>
        </Toolbar>
      </MastheadContent>
    </Masthead>
  )

  const sidebar = (
    <PageSidebar isSidebarOpen={navOpen} data-testid={TESTID.appNav}>
      <PageSidebarBody isFilled>
        <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
          <Nav aria-label="console">
            <NavList>
              {/* What the loaded modules' manifests declare, in their own order. */}
              {host.nav.map((item) =>
                item.module === 'config' ? (
                  <ConfigNav key={`${item.module}:${item.to}`} navCollapsed={navCollapsed} />
                ) : (
                  <NavItem key={`${item.module}:${item.to}`} isActive={location.pathname.startsWith(item.to)}>
                    <NavLink to={item.to} aria-label={item.label} title={navCollapsed ? item.label : undefined}>
                      <span className="pf-v6-c-nav__link-icon" aria-hidden="true">{NAV_ICON[item.icon ?? ''] ?? <ListIcon />}</span>
                      {!navCollapsed && <span className="pf-v6-c-nav__link-text">{item.label}</span>}
                      {item.to === '/conversations' && (unread.data?.unreadTotal ?? 0) > 0 && (
                        <Badge
                          isRead={false}
                          data-testid="unread-badge"
                          style={
                            navCollapsed
                              ? { position: 'absolute', top: 2, right: 6, fontSize: 10, minWidth: 16, height: 16, lineHeight: '16px', padding: '0 4px' }
                              : { marginLeft: 8 }
                          }
                        >
                          {unread.data?.unreadTotal}
                        </Badge>
                      )}
                    </NavLink>
                  </NavItem>
                ),
              )}
            </NavList>
            {/* The conversations module's scopes, when it is loaded and the sidebar is open. */}
            {!navCollapsed && host.nav.some((n) => n.to === '/conversations') && (
              <div className="wk wk-side wk-embedded-scopes">
                <ConversationScopes folded={false} onPicked={() => undefined} />
              </div>
            )}
          </Nav>
          <div style={{ marginTop: 'auto', padding: 8, textAlign: navCollapsed ? 'center' : 'right' }}>
            <Button
              variant="plain"
              aria-label={navCollapsed ? 'Expand navigation' : 'Collapse navigation'}
              aria-expanded={!navCollapsed}
              onClick={toggleNav}
              icon={navCollapsed ? <AngleDoubleRightIcon /> : <AngleDoubleLeftIcon />}
            />
          </div>
        </div>
      </PageSidebarBody>
    </PageSidebar>
  )

  return (
    <Page
      masthead={masthead}
      sidebar={sidebar}
      className={navCollapsed ? 'ao-nav-collapsed' : undefined}
      // `mobileView` is PatternFly's own computed verdict for the resize that
      // just happened — honoured here rather than overwritten, since always
      // forcing the nav back OPEN is what left it `pf-m-expanded` over the
      // content at any narrow width, permanently.
      onPageResize={(_e, { mobileView }: { mobileView: boolean }) => setNavOpen(!mobileView)}
      // Without this, PatternFly's `.pf-v6-c-page__main-container` keeps its
      // default `align-self: start` and sizes to its CHILDREN's content
      // height instead of stretching to the grid row PatternFly already sized
      // to the full viewport height below the masthead — which is what let
      // the chat view's content area stop partway down the screen with empty
      // space below it, or visibly resize as its own content changed, instead
      // of staying pinned to the viewport the way `ChatView`'s `flex: 1,
      // minHeight: 0` chain assumes its ancestors already are.
      isContentFilled
    >
      <Boundary>
        {host.ready ? (
          // The modules' pages are drawn in the page vocabulary both looks share (`.wk`), so they
          // sit inside the masthead and the sidebar the way the workspace's own panes do.
          <div className="wk wk-embedded" data-look-root="classic">
          <Routes>
            <Route path="/" element={<Navigate to={host.nav[0]?.to ?? '/'} replace />} />
            {/* The routes the loaded modules' manifests declare, and nothing else. */}
            {moduleRouteElements(host.modules, session.data)}
            <Route path="*" element={<Empty title="Not found">That page does not exist.</Empty>} />
          </Routes>
          </div>
        ) : (
          <Loading />
        )}
      </Boundary>
    </Page>
  )
}
