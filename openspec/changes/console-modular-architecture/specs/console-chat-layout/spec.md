## ADDED Requirements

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

## REMOVED Requirements

### Requirement: Conversations are one view with four columns
**Reason**: It described the four-column layout of the `classic` look, which is removed. Every other requirement in this capability is kept because the `workspace` look has the same behaviour. What held for every look is restated in the requirement added above.

**Migration**: None for an operator. The `workspace` look's layout is specified by `console-workspace-look`, and a link naming a conversation keeps working.
