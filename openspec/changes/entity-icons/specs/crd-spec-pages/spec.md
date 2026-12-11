## ADDED Requirements

### Requirement: A kind's spec page and navigation entry carry the kind's icon

Each spec page for a kind the `entity-icons` capability gives a default to
SHALL show that kind's default icon beside its title. The kind's entry in the
navigation group SHALL show the same icon beside its name.

The icon SHALL be the site's checked copy of the console's built-in drawing,
named by the page or the navigation data and drawn by the theme. A page SHALL
NOT embed the artwork.

A kind with no default SHALL carry no icon on its page or its entry.

Each authored kind's generated field table SHALL list the `icon` field, and
the page SHALL state the kind's default icon by its `aops:` name.

#### Scenario: A reader scans the kinds in the sidebar

- **WHEN** a reader opens any page in either theme
- **THEN** every kind's navigation entry that has a default shows its icon,
  legible on that theme's ground
- **AND** the icon is the one the console shows for that kind

#### Scenario: A reader looks up how to change an icon

- **WHEN** a reader opens the Channel spec page
- **THEN** the field table lists `icon`, and the page names the Channel
  kind's default

#### Scenario: A kind the console does not show

- **WHEN** a reader opens the ConversationInput spec page
- **THEN** the page and its navigation entry carry no icon
