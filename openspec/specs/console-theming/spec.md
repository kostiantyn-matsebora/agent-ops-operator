# console-theming Specification

## Purpose

How the console is coloured. A theme is a named set of semantic tokens held in a registry. A viewer, a link or an install chooses one, independently of the colour scheme and of the look.

Modules draw with tokens only, so every theme reaches every module without a module change.

## Requirements

### Requirement: Colour scheme, theme and look are three independent choices

The console SHALL keep three choices apart.

| Choice | Decides | Values |
|---|---|---|
| Colour scheme | light or dark | light, dark, auto |
| Theme | the named token set | any registered theme |
| Look | the shell layout only | any registered look |

Every theme SHALL define both schemes. Changing one choice SHALL NOT change another.

#### Scenario: Choices combine

- **WHEN** a viewer selects a theme, then dark, then another look
- **THEN** the theme and the dark scheme are unchanged by the look switch

#### Scenario: Every theme honours both schemes

- **WHEN** a registered theme is shown in light and in dark
- **THEN** it defines every contract token in each scheme

### Requirement: A theme is a named token set in a registry

The console SHALL hold a registry of themes. Each theme SHALL have an identifier, a label and a value for every token of the theme contract in both schemes. A theme SHALL carry no markup and no layout.

The console SHALL ship one theme, the default theme, whose values are the console's palette from before this change, except the status ramp retuned below. Adding a theme SHALL need one new definition and one registry entry and no change to a module, a look or the shell.

#### Scenario: The default theme is the current palette

- **WHEN** the console is shown with the default theme
- **THEN** every colour is the one the console drew before this change, except the status ramp's retuned lightness steps

#### Scenario: A theme is added

- **WHEN** a developer registers a theme that defines every contract token
- **THEN** it appears in the theme control and applies to every module with no other change

### Requirement: The theme contract names every semantic token

A theme SHALL define each of these tokens. A token SHALL be named for its role and never for a hue.

| Group | Tokens |
|---|---|
| Brand | `--ao-brand`, `--ao-brand-soft`, `--ao-brand-strong`, `--ao-on-brand` |
| Accent | `--ao-accent`, `--ao-accent-soft`, `--ao-on-accent` |
| Status | `--ao-success`, `--ao-warning`, `--ao-danger`, `--ao-neutral` |
| Surfaces | `--ao-canvas`, `--ao-surface`, `--ao-surface-alt` |
| Text | `--ao-text`, `--ao-text-subtle` |
| Borders | `--ao-border`, `--ao-border-strong` |
| Code | `--ao-code-bg`, `--ao-code-comment`, `--ao-code-keyword`, `--ao-code-name`, `--ao-code-number`, `--ao-code-string` |
| Graph | `--ao-edge-idle`, `--ao-lane-border`, `--ao-lane-fill` |

A theme that omits a token SHALL be refused at registration with the theme id and the token name. The tokens the signal card uses for severity SHALL stay those the published `console-adapter` capability names for the signal card.

#### Scenario: A theme missing a token is refused

- **WHEN** a theme is registered without `--ao-danger`
- **THEN** registration fails and names the theme and the token

### Requirement: The status ramp stays distinguishable without hue

In every theme and scheme the four status tokens SHALL differ from one another in lightness as well as in hue. Each SHALL reach a contrast ratio of at least 3 to 1 against the surface it is drawn on.

The default theme's ramp is retuned for this: the light scheme's warning and neutral and the dark scheme's success and danger are adjusted so the four separate in grayscale while each keeps at least 3 to 1 against its surface. Every other token keeps its value.

The console SHALL NOT convey a status by colour alone. Every status SHALL also carry an icon or a word.

#### Scenario: A grayscale render still separates statuses

- **WHEN** a screen showing success, warning, danger and neutral is rendered in grayscale
- **THEN** each of the four is distinguishable from the others

#### Scenario: Colour is never the only signal

- **WHEN** a row shows a failing condition
- **THEN** it carries an icon or a word that names the status

### Requirement: The theme in force is resolved in a fixed order

The theme SHALL be resolved in this order.

1. A `theme` query parameter naming a registered theme.
2. The viewer's stored choice.
3. The install's default theme.
4. The build's default theme.

The query parameter SHALL apply to that page load only and SHALL NOT overwrite the stored choice. A name that is not registered at any step SHALL be skipped and resolution SHALL continue with the next step.

A stored choice that is no longer registered SHALL be replaced.

#### Scenario: A link pins a theme for one load

- **WHEN** the console is opened with `?theme=<registered>` by a viewer who stored another
- **THEN** the linked theme is shown and the stored choice is unchanged

#### Scenario: An unknown name falls through

- **WHEN** the stored choice names a theme this build does not register
- **THEN** the install default is shown, or the build default if that is not registered either, and the stored value is replaced

#### Scenario: The viewer's choice outranks the install

- **WHEN** the install names one theme and the viewer has chosen another
- **THEN** the viewer's theme is shown

### Requirement: The viewer chooses a theme and it persists

The header SHALL carry a control that lists every registered theme and marks the active one. The control SHALL be absent while only one theme is registered.

Choosing a theme SHALL apply it without a reload and SHALL be stored for that viewer in the browser.

#### Scenario: One theme shows no control

- **WHEN** only the default theme is registered
- **THEN** the header shows no theme control

#### Scenario: The choice survives a reload

- **WHEN** a viewer selects a theme and reloads
- **THEN** the console opens in that theme

### Requirement: The chart names the install's default theme

The chart SHALL add `console.defaultTheme` with the default `default`. The value SHALL reach the console backend as a key of the console `Channel`'s `config`, and the console backend SHALL return it with the session.

A value that is not a theme the build registers SHALL fail the render and name the accepted values. The browser's fall-through rule is unchanged.

Changing the value SHALL NOT change any viewer's stored choice.

#### Scenario: The default renders

- **WHEN** the chart is rendered with no value for `console.defaultTheme`
- **THEN** the console is told `default`

#### Scenario: An unknown value fails the render

- **WHEN** the chart is rendered with `console.defaultTheme: sparkly`
- **THEN** the render fails and names the accepted values

### Requirement: Modules use tokens only and a check enforces it

A module and the shell SHALL take every colour from the contract tokens. They SHALL NOT contain a literal colour and SHALL NOT define a CSS custom property outside the contract.

They MAY read a variable defined by the component library, because the shell binds the library's variables to the contract tokens.

Until a second theme ships, a module MAY also read the shared `ao-*` shell classes and the theme-owned `--ao-` colour tokens. This is the bounded colour seam a second theme closes (`console-modules`).

A required check SHALL fail the build on a literal colour or on a custom property defined outside the contract. The failure SHALL name the file and the rule. The default theme's own stylesheet is the bounded exception until the theming follow-up extracts its literal colours into the contract (`console-modules` rule c).

#### Scenario: A hard-coded colour fails

- **WHEN** a module's stylesheet contains a literal colour
- **THEN** the check fails and names the module and the file

#### Scenario: A private variable fails

- **WHEN** a module defines a custom property that is not a contract token
- **THEN** the check fails and names the module and the property

#### Scenario: A module reads the bounded colour seam

- **WHEN** only the default theme is registered and a module reads a shared `ao-*` shell class or a theme-owned `--ao-` colour token
- **THEN** the check passes, the bounded seam a second theme closes

#### Scenario: The default theme's stylesheet keeps its literal colours

- **WHEN** the check runs over the default theme's own stylesheet
- **THEN** its literal colours are the bounded exception and the check passes until the theming follow-up extracts them

### Requirement: Every module is rendered under every registered theme

A visual test SHALL render each registered module under each registered theme in both colour schemes. A theme that leaves a module unreadable, or a module that ignores a token, SHALL fail the run and name the module, the theme and the scheme.

#### Scenario: A new theme is checked against every module

- **WHEN** a theme is registered
- **THEN** the visual run covers every module under it and fails if any page is unreadable
