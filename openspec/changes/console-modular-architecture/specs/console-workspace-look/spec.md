## RENAMED Requirements

- FROM: `### Requirement: The other pages keep their structure`
- TO: `### Requirement: Module pages are drawn by the look and say what the module says`

## MODIFIED Requirements

### Requirement: The workspace look presents conversations as one workspace

The `workspace` look SHALL present conversations as a navigation panel, a list
and a thread. Opening a conversation SHALL replace the thread and SHALL NOT
leave the view.

The navigation panel SHALL carry the navigation entries of the registered
modules, the channel, the conversation scopes with their counts, and the
pipelines and coordinators.

The list SHALL collapse to icons and the navigation panel SHALL collapse to
icons. Both SHALL keep their badges when collapsed. The viewer's pane sizes and
collapsed states SHALL be stored per viewer, under keys of this look.

#### Scenario: A link lands in the workspace

- **WHEN** a link naming a conversation is opened
- **THEN** the thread shows that conversation with the list beside it

#### Scenario: Collapsing keeps the counts

- **WHEN** the navigation panel is collapsed
- **THEN** each scope still shows its badge

#### Scenario: An absent module has no entry

- **WHEN** a module is not registered
- **THEN** the navigation panel carries no entry for it

### Requirement: Module pages are drawn by the look and say what the module says

The look SHALL host the pages that the registered modules provide. A module's
page SHALL keep the sections, the order and the fields the module gives it.
The look SHALL change how a page is drawn and SHALL NOT change what it says.

The Configuration browser SHALL keep its kind index, its per-kind tables and its
object pages with Overview and YAML.

#### Scenario: A page has the same sections across registered looks

- **WHEN** a module's page is shown in each registered look
- **THEN** each shows the same cards and tables in the same order

### Requirement: The header carries only controls that work

The header SHALL show a control only where it does something in this deployment. A sign-out control SHALL appear only where the console's authentication offers one.

A look control and a theme control SHALL each appear only while more than one look or more than one theme is registered.

#### Scenario: No sign-out without a session

- **WHEN** the console is configured with a shared token and no session
- **THEN** the header shows no sign-out control

#### Scenario: No switcher for a single choice

- **WHEN** one look and one theme are registered
- **THEN** the header shows neither a look control nor a theme control
