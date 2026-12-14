## MODIFIED Requirements

### Requirement: Presentation beyond prose is a named component, not page markup

A page needing a form the prose elements do not provide SHALL name a component
class the theme styles, using the markdown engine's attribute syntax. It SHALL
NOT contain HTML markup, inline styles or script, and the component's rule SHALL
carry no words.

A component SHALL be general — usable by any page that needs that form — and
SHALL NOT be styling introduced for one page. Content SHALL NOT move into
`_includes/` or `_data/` to obtain a visual form; both are theme scope and hold
no product prose.

The site SHALL provide a **card grid** for a set of peer concepts, a **callout**
for a statement a page is built around, a **tabbed panel set** for a series of
alternative views of one subject, and a **player** for a recording. The callout
SHALL be visually distinct from the plain blockquote, which sets a passage ASIDE:
the two carry opposite emphasis and SHALL NOT render alike.

The tabbed panel set SHALL be named on an ordinary markdown list, one list item
per panel, whose leading emphasised phrase is the tab's label and whose remaining
content is the panel. **Every word and every image SHALL live in the page.** The
theme SHALL supply only the tab strip, the panel geometry and the selection
behaviour.

**The player SHALL be named on an ordinary markdown link** whose target is the
recording and whose content is the poster image with its alt text. The page
therefore names the two files and writes the words, and the theme supplies the
element, its controls and its frame. A page SHALL NOT write a video element,
a source, a control or a poster attribute.

**With scripting unavailable every component SHALL degrade to its own content** —
the tabbed panel set to the labelled list, in order, with every panel visible,
and the player to the poster image linking to the recording. A page SHALL NOT
depend on a component's behaviour to make its content complete or comprehensible.

A component no page uses SHALL be removed rather than kept for a future one.

Where a component draws a kind's icon it SHALL use the kind's default from the
console's built-in set (`platform/console/ui/src/icons/builtin.ts`), copied on
the same terms as the palette and the mark. The copy is one-directional, and
it SHALL follow the theme's colour rather than carry a baked-in one.

The site SHALL carry an icon for every kind the `entity-icons` capability
gives a default to, and for no other name. A check SHALL fail the build when
the site's copy and the console's set disagree on a kind's drawing, so a
changed icon cannot ship in one place only.

#### Scenario: A glyph must follow the theme

- **WHEN** a kind's icon is rendered in either theme
- **THEN** it takes the theme's own colour, and no colour is baked into the
  copied artwork

#### Scenario: The console's icon for a kind changes

- **WHEN** a kind's default drawing is changed in the console's built-in set
  and the site's copy is left as it was
- **THEN** the check fails and names the kind

#### Scenario: A page presents the kinds

- **WHEN** a page names a kind's icon on a card title
- **THEN** the card shows the icon the console's Configuration index shows for
  that kind

#### Scenario: A page presents alternative views of one subject

- **WHEN** a page names the tabbed panel set on a markdown list
- **THEN** one tab is shown per list item, labelled with that item's leading
  emphasised phrase, and selecting a tab shows that item's content

#### Scenario: A page publishes a recording

- **WHEN** a page names the player on a link wrapping a poster image
- **THEN** the theme renders a player with controls, the poster on its face, and
  the recording fetched only when the reader starts it

#### Scenario: Scripting is unavailable

- **WHEN** a page carrying a tabbed panel set is read with scripting disabled
- **THEN** every panel is visible in document order with its label, and no
  content is hidden, truncated or replaced by a placeholder

#### Scenario: A tab is linked directly

- **WHEN** a reader arrives at a page with a fragment naming one of its tabs
- **THEN** that tab is the selected one on arrival
