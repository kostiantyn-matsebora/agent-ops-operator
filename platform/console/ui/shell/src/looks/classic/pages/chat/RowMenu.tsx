import { useState, type Ref } from 'react'
import {
  Divider, Dropdown, DropdownItem, DropdownList, MenuToggle, type MenuToggleElement,
} from '@patternfly/react-core'
import { EllipsisVIcon } from '@patternfly/react-icons'
import type { ConversationSummary } from '../../../../api/types'

// `console-quick-actions` spec: "An action the conversation's state or the
// viewer's rights do not allow SHALL be absent, never disabled without a
// reason" — every branch below OMITS an item rather than greying it out.

export interface RowMenuProps {
  row: ConversationSummary
  canWrite: boolean
  /** Close/reopen/delete and the read marks now run over the command
   * credential (channel-output-only task 6.4) — absent, every one of them
   * is OMITTED rather than offered to fail. Exit runtime is unaffected: it
   * is a typed `/exit` chat command, never a /command/* call. */
  canCommand: boolean
  /** A per-person watermark exists to rewind — absent under a shared token (design D-E). */
  hasReader: boolean
  onMarkRead: () => void
  onMarkUnread: () => void
  onOpenNewTab: () => void
  onCopyLink: () => void
  onReopen: () => void
  onExitRuntime: () => void
  onClose: () => void
  onDelete: () => void
}

function renderToggle(title: string, open: boolean, onToggle: () => void) {
  return function MenuToggleFor(toggleRef: Ref<MenuToggleElement>) {
    return (
      <MenuToggle
        ref={toggleRef}
        variant="plain"
        aria-label={`actions for ${title}`}
        onClick={onToggle}
        isExpanded={open}
      >
        <EllipsisVIcon />
      </MenuToggle>
    )
  }
}

export function RowMenu(props: Readonly<RowMenuProps>) {
  const { row, canWrite, canCommand, hasReader } = props
  const [open, setOpen] = useState(false)
  const title = row.title || row.name
  const isMember = Boolean(row.causedBy)
  const isClosed = row.phase === 'Closed'
  const isUnread = (row.unreadCount ?? 0) > 0

  function act(fn: () => void) {
    return () => {
      setOpen(false)
      fn()
    }
  }

  // A MEMBER holds no channel binding of its own, so none of mark unread/read,
  // reopen, exit runtime, close or delete ever apply to it — the row menu
  // offers only navigation (console-quick-actions, console-conversation-tree).
  const items = isMember
    ? [
        <DropdownItem key="new-tab" onClick={act(props.onOpenNewTab)}>Open in new tab</DropdownItem>,
        <DropdownItem key="copy-link" onClick={act(props.onCopyLink)}>Copy link</DropdownItem>,
      ]
    : [
        isUnread ? (
          canCommand && <DropdownItem key="mark-read" onClick={act(props.onMarkRead)}>Mark read</DropdownItem>
        ) : (
          hasReader && canCommand && (
            <DropdownItem key="mark-unread" onClick={act(props.onMarkUnread)}>Mark unread</DropdownItem>
          )
        ),
        <Divider key="d1" />,
        <DropdownItem key="new-tab" onClick={act(props.onOpenNewTab)}>Open in new tab</DropdownItem>,
        <DropdownItem key="copy-link" onClick={act(props.onCopyLink)}>Copy link</DropdownItem>,
        // Every item below this divider is canWrite-gated, so the divider
        // itself would otherwise be the LAST rendered item for a read-only
        // viewer — a trailing separator with nothing below it.
        canWrite && <Divider key="d2" />,
        !isClosed && canWrite && (
          <DropdownItem key="exit" onClick={act(props.onExitRuntime)}>Exit runtime</DropdownItem>
        ),
        // Close/reopen/delete also need the command credential — absent, they
        // are omitted rather than left to fail at click time (task 6.4).
        !isClosed && canWrite && canCommand && (
          <DropdownItem key="close" isDanger onClick={act(props.onClose)}>Close</DropdownItem>
        ),
        isClosed && canWrite && canCommand && (
          <DropdownItem key="reopen" onClick={act(props.onReopen)}>Reopen</DropdownItem>
        ),
        isClosed && canWrite && canCommand && (
          <DropdownItem key="delete" isDanger onClick={act(props.onDelete)}>Delete</DropdownItem>
        ),
      ].filter((it): it is React.JSX.Element => Boolean(it))

  return (
    <Dropdown
      isOpen={open}
      onOpenChange={setOpen}
      toggle={renderToggle(title, open, () => setOpen((v) => !v))}
      popperProps={{ position: 'right' }}
    >
      <DropdownList>{items}</DropdownList>
    </Dropdown>
  )
}
