## The site's shell and mechanics

`CLAUDE.md` beside this file governs how a PAGE reads — its structure, the
command tabs, the components it may name, the table rules and the pre-flight
lint. What is here is the directory around those pages.

**Reference pages** — `concepts.md` (CRDs plus capability resolution),
`contracts.md` (the manager-owned surfaces: aops MCP server, activity,
introspection, metrics, HTTP API), and one page per bundle subchart.

**`contracts/runtime.md`, `contracts/channel-adapter.md` and
`contracts/signal-adapter.md` are published, not reference pages** — each
carries front matter, its own permalink (`/contracts/runtime/`,
`/contracts/channel-adapter/`, `/contracts/signal-adapter/`), and a
"Specifications" nav entry (`_data/nav.yml`). Same promotion as the
Integrations group's four pages.

**The published site's Jekyll source** — `_config.yml`, `_layouts/`,
`_includes/`, `_data/nav.yml`, `assets/` (css, js, vendored Red Hat fonts (the domain-model figure's only), the
exported diagrams, the console screenshots and the landing recording).

### What each page owes, beyond the table

- **`index.md`'s order IS written in the page**, and `home.html` places one
  `<h1>` and nothing else.
  - **The layout used to SPLIT the rendered content at its first `<h2>`** and
    drop a row of stat tiles into the seam. Both are gone, along with `lede:`,
    `eyebrows:` and `stats:` — so a section now renders where the page wrote it,
    and the page can put its own chips between its sentence and its panel set.
  - **There is no diagram block in the layout and no `diagram:` front matter.**
    The strip is page content, which is what lets the picture's alt text and
    the manifest be the page's own words.
- **`introduction.md` carries no sentence a field rename would break.** That
  belongs in `concepts.md`.
  - **It is TWO SECTIONS — understand the concepts, follow the guides — and
    stays that way.** Anything else is a guide or a reference page. The
    signal-to-answer lifecycle is the first guide owed, not a section here.
- **`getting-started.md` ends where a getting-started page should:** at
  something working. Wiring is the NEXT card, not its last section — and that
  card owns every expectation, flag and failure mode.
  - **Its test is "would the reader TYPE it or READ it".** What they type is on
    the page, what they read ABOUT is a link. That is why README keeps only the
    commands.
- **`installation.md` puts decisions before commands**, values grouped by the
  decision they serve, bundle values left to their own pages.

### The build, not a page

- **The FRAMES are the reproducible artifact, not the MP4.** Review the beat
  script and the frames. Nobody is to make the encoder deterministic.
- **`_layouts/page.html` is what `introduction.md` uses**, via
  `jekyll-default-layout`: front matter makes a file a page, and a missing
  layout then DOES fail the build.

### `diagrams/`

**Holds the drawio SOURCE plus THREE generators, and they are not
interchangeable.**

| Source | Writes | For |
|---|---|---|
| `agent-ops.drawio` + `export.py` | `assets/img/agent-ops-{light,dark}.svg` | the page-scale picture the landing page links |
| `readme-flow.py` | `assets/img/readme-flow-{light,dark}.svg` | the README column and the landing page's first tab |
| `threat-model.py` | `assets/img/security/threat-model-{light,dark}.svg` | the security page's trust boundaries |

- **The GUIDE, INTEGRATION, RUNTIME and SECURITY diagrams are not here.** They
  are specs in `.github/scripts/docs_diagrams.py` (`DIAGRAMS`,
  `INTEGRATION_DIAGRAMS`, `RUNTIME_DIAGRAMS`, `SECURITY_DIAGRAMS`, each with
  its `dir`), rendered by `docs-generate.py`, and CI
  fails on a stale one. The security page's four smaller illustrations are in
  that same dict, told apart by a `dir` key — a guide entry states none and
  lands in `assets/img/guides/`.
- **`threat-model.py` is NOT run by CI**, exactly as `readme-flow.py` is not.
  Both are run by hand and their output committed, so editing one and forgetting
  to run it ships a stale drawing silently.
- **AUTHOR A DRAWING AT THE FRAME'S WIDTH.** `.ao-diagram` is
  `min-width: 42rem` inside a column that is 616px at 1280 and 720px above 1440,
  so a wider canvas is scaled DOWN and its labels go with it. A 980px threat
  model rendered every label at 0.69 and was unreadable. 760px renders at
  0.88–0.95.
  - **A PORTRAIT drawing is the other failure.** The same picture at 672×872 was
    perfectly readable and filled the whole screen. Landscape, one glance.
- **A diagram followed by a TABLE needs a sentence between them.** The theme
  gives the diagram's paragraph `margin: 0`, so a table butts straight against
  the frame.

**Run the drawio exporter, never the exporter by hand.** It writes BOTH theme variants of the
one exported page (two SVGs) and repaints the dark one's icon ink, which drawio
cannot do because the icons are embedded images.

TWO drawio pages, and only one is exported:

| Page | Is |
|---|---|
| `site` | the whole argument behind the landing page's full-size link |
| `why` | the standalone poster — rendered on demand, never committed |

**There WAS a third**, `landing`, compressed to 950px for the landing page's own
strip, and it is deleted along with its two exports.

- **The landing page shows the readme-flow PICTURE now** — the same generated
  drawing the README carries, named once (`readme-flow-light.svg`) and
  theme-resolved.
  - **The animated presentation that preceded it is DELETED**, component and
    all — it restated the drawing one beat at a time, which was a second
    statement of one model, kept in step by hand.
  - **Its history is the `landing-presentation` spec's archive**, not this
    file. The term `ao-presentation` is in the retired vocabulary.
- **One statement of the model, generated.** A wording change is an edit to
  `readme-flow.py` and a re-run, and both the README and the landing page
  pick it up.

### The site shell

**The chrome follows the console's `workspace` look: rounded panes floating on
the canvas.** The masthead, the navigation and each page's content column are
`--ao-radius` (10px) panes, one `--ao-inset` from the window edge and from each
other.

The active nav entry is a pill. The on-this-page rail sits bare on the canvas.

The palette is unchanged, and the type is the console's stack: Inter, then the
system face. The `--wk-*` tokens are the console's alone and are NOT copied here.

**A nav entry may carry an icon** — the Integrations and Runtimes groups do.

- `_data/nav.yml` names the file from `assets/img/logos/`, never the
  stylesheet — same rule as the chip sets.
- The sidebar renders it at `1em` with an empty `alt`, and a themed pair is
  named by its `-light` file for `themed.js` to resolve.
- **The CRDs group carries an icon too, a different way.** Each entry names
  the kind's own `kind:` key, the contract's kebab name, and the sidebar
  draws it as an `.ao-icon-<kind>` mask (entity-icons D-7) — the kind's
  default, never a file from `assets/img/logos/`. `ConversationInput` has
  no default and carries no `kind:`.

**Astro Starlight's geometry**, read off that site's own stylesheet and verified
against it live: BOTH rails 18.75rem, and the leftover SPLIT EVENLY between the
left gutter and the right container.

**THE TEXT COLUMN IS NOT FIXED, AND "45rem FIXED" IS THE CORRECTION.** Starlight
sizes it from WHICH RAILS THE PAGE CARRIES, and we had only the first rung:

| Page has | Column | Sits |
|---|---|---|
| sidebar + on-this-page rail | 45rem | flush against the rail |
| sidebar, NO rail | **58rem** | CENTRED in what the navigation leaves |
| no sidebar at all | 67.5rem | centred |

- **A page declining the rail kept the narrow measure AND lost the track that
  justified it** — a 720px column pinned to the navigation with 380px of nothing
  to its right, measured at 1440. That was the landing page, and it is the whole
  of why it read as a reference page with a lot on it.
- **`--ao-measure-wide` is the second rung**, and `index.md` reaches it by
  declaring `toc: false` — declining the rail IS the decision to widen.
- **The 58rem rung is the REFERENCE SITE'S OWN OVERRIDE**, not Starlight core:
  `html[data-has-sidebar]:not([data-has-toc])` in its `@layer components`. Core
  ships the first and third rows only.

The rail keeps its width at that container's left, so its half is empty space
PAST the rail, never a fatter rail.

**Reproduced with an explicit `--ao-leftover`**, because `minmax(base, 1fr)` on
two tracks does NOT share a remainder: `fr` sizes against the whole free space,
so both tracks come out the same WIDTH. That is what once gave an 810px rail
beside a 66px gutter.

**Body type is 15px.** The console's own is 14px, and the site sits a step above
it for reading. The system face is wider than Red Hat Text was, so the 50rem
column (a pane, padding included) reads about 90 characters.
