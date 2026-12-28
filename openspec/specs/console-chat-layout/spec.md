# console-chat-layout Specification

## Purpose

The console's conversations surface as one chat-shaped view: an inbox of scopes with counts, the list, the thread, and secondary views. Panes are resizable and the inbox collapses to icons. The layout is the `workspace` look's, the console's one look. The conversations module draws it.

## Requirements

### Requirement: The inbox column lists scopes, each with its count
The inbox column SHALL list, in this order: the filters Open, Working, Mine
and Errored, then every Ready Pipeline and Coordinator, then Closed. Open
SHALL be the scope the view lands on.

Open SHALL list root conversations whose phase is not `Closed`. Closed SHALL
list root conversations whose phase is `Closed`. The Closed scope SHALL be
labelled Closed everywhere it is named, and never Archive.

Each scope SHALL show its count where one is non-zero. The count SHALL be the
number of unread root conversations in that scope, computed by the
console-unread rule. A member conversation SHALL NOT be counted.

Mine SHALL mean conversations the viewer's own identity started or replied
in.

#### Scenario: The view lands on Open
- **WHEN** the operator opens the Conversations view with no scope chosen
- **THEN** the Open scope is selected and lists only conversations that are not closed

#### Scenario: A pipeline scope narrows the list
- **WHEN** the operator selects a Pipeline in the inbox
- **THEN** the list shows only open conversations attributed to that Pipeline, and the scope's count matches its unread rows

#### Scenario: Open counts unread roots
- **WHEN** three open root conversations are unread and one open root is read
- **THEN** the Open badge reads three

#### Scenario: Closed counts unread roots
- **WHEN** two closed root conversations hold unread messages and four closed roots are read
- **THEN** the Closed badge reads two

#### Scenario: Counts are unread messages, not changed rows
- **WHEN** a run is dispatched on a conversation the viewer has read
- **THEN** no scope's count changes

### Requirement: Keyboard moves the selection and opens it
`↑` and `↓` SHALL move the highlighted row, `Enter` SHALL open it, and
`⌘`-click or `Ctrl`-click SHALL add a row to the selection without opening
it. `Esc` SHALL clear the selection.

#### Scenario: Arrow keys walk the list
- **WHEN** a row is highlighted and the operator presses `↓` then `Enter`
- **THEN** the next row is highlighted and then opened in the thread pane

### Requirement: Panes resize, and the layout is a per-viewer convenience
A splitter between the inbox and the list, and one between the list and the
thread, SHALL resize the adjoining panes by dragging.

A double-click on a splitter SHALL restore that pane's default width. Each
pane SHALL have a minimum width below which it cannot be dragged.

The widths and the inbox's collapsed state are the viewer's own:

- they SHALL be remembered in the viewer's browser and nowhere else
- they SHALL NOT be written to any Conversation or server-side state
- a browser that cannot store them SHALL fall back to the defaults without error

#### Scenario: A width survives a reload
- **WHEN** the operator widens the list pane and reloads the page
- **THEN** the list pane opens at the width they chose

#### Scenario: Storage unavailable
- **WHEN** the browser refuses local storage
- **THEN** the view renders at the default widths and every function still works

The close confirmation's "don't ask again" opt-out is the same kind of
preference. It SHALL be remembered in the viewer's browser under its own key
(`agentops.console.skipCloseConfirm`), SHALL NOT be written to any server-side
state, and a browser that cannot store it SHALL ask every time.

#### Scenario: The close confirmation opt-out survives a reload
- **WHEN** the operator chooses "don't ask again" on the close confirmation and reloads the page
- **THEN** closing a conversation no longer asks for confirmation

#### Scenario: Opt-out storage unavailable
- **WHEN** the browser refuses local storage
- **THEN** closing a conversation asks for confirmation every time and still works

### Requirement: The inbox collapses to icons and keeps its badges
The inbox column SHALL collapse to an icon strip and expand again from a
control at its foot. Collapsed, every scope SHALL keep its icon, its name as
a hover label, and its unread badge.

#### Scenario: Collapsed badges still count
- **WHEN** the inbox is collapsed and a Pipeline scope has two unread conversations
- **THEN** that Pipeline's icon carries the badge 2

### Requirement: Secondary views are reached from the thread header
Runs, Graph, Sequence and YAML SHALL be reachable from the thread pane's
header and SHALL replace the transcript within the thread pane, never the
whole view. The transcript SHALL be the default.

#### Scenario: Opening the runs view
- **WHEN** the operator chooses Runs in the thread header
- **THEN** the run timeline replaces the transcript and the list stays beside it

### Requirement: The view fits narrow windows
Below a stated width the view SHALL show one column at a time — the list, or
the thread with a way back — so a phone or a narrow window is usable. No
column SHALL scroll sideways.

#### Scenario: A phone shows one column
- **WHEN** the window is narrower than the stated width
- **THEN** the list fills it, and opening a conversation shows the thread with a control back to the list

### Requirement: Closed conversations are reached through Closed only
The Conversations view SHALL NOT offer a control that includes closed conversations in any scope but Closed. Open, Working, Mine, Errored and every Pipeline and Coordinator scope SHALL exclude closed conversations always. Closed SHALL be the only scope showing closed conversations.

The "show closed" preference was removed. The view SHALL NOT read or write it, and any value left by an earlier version SHALL be ignored.

#### Scenario: No scope offers a closed toggle
- **WHEN** the operator selects any scope
- **THEN** the list header carries no "Show closed" control, which was removed

#### Scenario: A closed conversation is not in Working
- **WHEN** a conversation is closed while its last run was Working
- **THEN** it appears under Closed and under no other scope

#### Scenario: A value from the removed preference is ignored
- **WHEN** the browser holds a "show closed" value from an earlier version
- **THEN** the view behaves as if it were absent and every scope but Closed excludes closed conversations

### Requirement: Conversations are one view and the URL names the open conversation
The console SHALL present conversations as ONE view. Opening a conversation SHALL replace the thread and SHALL NOT leave the view. The arrangement of the panes is the look's own.

In this capability the **inbox** SHALL mean the panel that lists the scopes. In the `workspace` look it is the navigation panel's scope section. A **column** and a **pane** SHALL mean the same thing, one of the inbox, the list and the thread.

The URL SHALL name the open conversation, so a link opens the view with that conversation selected and the list beside it. This SHALL hold in every look.

#### Scenario: Switching stays in place
- **WHEN** a conversation is open and the operator selects another row
- **THEN** the thread shows the second conversation and the list stays where it was

#### Scenario: A link lands in the view
- **WHEN** a link naming a conversation is opened
- **THEN** the view opens with that conversation in the thread and the list beside it
