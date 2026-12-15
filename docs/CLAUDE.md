# Claude context — docs/ (the published site)

Rules for the pages an adopter reads. The root `CLAUDE.md` routes WHICH document
receives what. This file governs HOW a page under `docs/` is written and built.

@.claude/site.md

**`docs/` IS the site root.** GitHub Pages builds it from `master` (Deploy from a
branch → `/docs`), so there is no workflow, no Gemfile and no Ruby in anyone's
path. Plugins are limited to the set Pages enables by default.

## The site's pages

| Page | Owns |
|---|---|
| `index.md` | the name, the essence sentence, two actions, the tab strip (the flow picture, the recording, the manifest), `What agent-ops is` and `What it gives you` as tile sets, the console strip, paths onward |
| `introduction.md` | the model — two sections, concepts and guides, no reference detail. Concepts is the domain-model diagram, every kind linking its spec page |
| `crds/<kind>.md` | one CRD each: hand prose around the generated `crd-example` and `crd-fields` blocks, permalink `/crds/<kind>/` |
| `getting-started.md` | the read-only DEMO walkthrough, console-first |
| `console-guide.md` | what the console is FOR: its views, and the authentication decision |
| `security.md` | the THREAT MODEL — trust boundaries, the flows that cross them, the control on each, the platform's own posture and the residual risk. **No values table, no default, no control YAML**: those are `installation.md`'s |
| `installation.md` | the REAL install: the commands, the first route, the storage access mode — one decision, four keys (`accessModes`, `storageClassName`, the state servers' own `nats.persistence.storageClassName`, and `persistence.workspace.accessModes` for a shared workspace) — and the conversations namespace (`global.agentops.conversationNamespace`, `global.agentops.createConversationNamespace`). **No exhaustive values** |
| `configuration.md` | every value the chart takes — a REFERENCE page read on GitHub, not a site page |
| `integrations/<system>.md` | one integration each: what starts work, what it may reach, where it answers, what turning it on costs |
| `runtimes/<vendor>.md` | one runtime each: what it EXECUTES, what it NEEDS from you, where its context lives, what turning it on costs |
| `guides/*.md` | one adoption tier each, in learning order — hand-written prose around GENERATED resource blocks |

- **THE LINE BETWEEN THE TWO IS IRREVERSIBILITY, not importance.** A setting
  belongs on `installation.md` only when a later `helm upgrade` cannot undo it —
  the storage access mode and the conversations namespace. A PVC's
  `accessModes` and `storageClassName` are both part of its immutable `spec`,
  so getting either wrong means deleting the claim, not upgrading past it.
  Moving the conversations namespace means closing conversations and
  rebinding every claim's PV.
  - **Two earlier "irreversible" settings were WRONG, not merely importance
    calls, and are gone rather than reworded.** CRD ownership named a decision
    that does not exist — Helm never deletes CRDs from a chart's `crds/`
    directory, and the keep annotation is on the PVC, not a CRD. The model
    credential has no default to get wrong. There is nothing to undo, only a
    different Secret to create.
  - **`allowPodExecution` READS like an install decision and is not one.** It
    defaults to `false`, so an install cannot come up over-privileged, and
    granting it later is an upgrade like any other.
  - **The page was 775 lines and is 204.** It documented every value
    exhaustively, which the rule two paragraphs down already forbade — a reader
    deciding whether to try this scrolled a reference manual first.
- **`console-guide.md` is published at `/console/`.** `console.md` is the
  untouched reference and keeps its own URL.
  - **What the console is FOR goes to the guide.** What it IS goes to the
    reference.
- **THERE IS NO INTEGRATION INDEX PAGE, AND THE NAV GROUP IS THE INDEX.** A
  page listing what `_data/nav.yml` already lists is a second navigation written
  by hand, edited in step with the first forever.
  - **A name with no page of its own leads to whatever owns it** — the console to
    the console guide, cron and bring-your-own to `guides/signal-adapter.md`,
    any MCP server to `guides/toolsets.md`.
- **AN INTEGRATION PAGE IS NAMED FOR THE SYSTEM, NEVER FOR THE SUBCHART.**
  `integrations/home-assistant.md`, not `ha.md`. Packaging is renamed when its
  scope is understood better — `vm-bundle` → `prometheus-bundle` → `prometheus`
  — and a reader's bookmark should survive that.
  - **The four answer the same four questions in the same order**, which is the
    `Pipeline`'s own: what starts work, what it may reach, where it answers,
    what it costs to turn on.
  - **"Where it answers" is OMITTED where the system carries no answers**, never
    left present and empty. Telegram is the only one that has it.
  - **NO EXHAUSTIVE VALUES TABLE, AND NO RENDERS TABLE.** An integration page
    is a page an adopter meets first, not a reference page — it names the
    handful of values with no sane default, states the one real decision in
    prose, and points everything else at the chart's own `values.yaml`.
    `kubernetes`/`prometheus`/`home-assistant`/`pulse` all carried both once
    and were cut to the same shape `installation.md` was (775 lines to 204).
    The generated blocks stay for `guides/`, `crds/` and
    `runtimes/<vendor>.md` — pages that ARE reference pages.
  - **A RUNTIME IS NOT AN INTEGRATION.** A runtime is what EXECUTES an agent,
    not a seam a Pipeline wires, and three of the four questions would be
    blank. It has a page KIND of its own, `runtimes/<vendor>.md`, in the
    Runtimes nav group, answering its own four: what it executes, what it
    needs, where its context lives, what it costs. Every shipped runtime has
    one — `claude` (the reference runtime, first in the group), `claude-cli`,
    `ollama`, `copilot`. `docs/claude.md` is deleted — `runtimes/claude.md`
    took its content, exactly as the spec pages took `cr-reference.md`'s.
  - **The `renders` marker applies to a runtime bundle too.** It has no
    sub-components, so the whole of it is the generator's "Always" row.
  - **A page states no exhaustive values.** `helm show values` is the list, and
    a hand-copied inventory rots.
- **Every product asset is build output**, never a hand capture, and every one
  is rendered from ONE curated fixture that names no real cluster.
  - **The screenshots** — `npm run screenshots` in `console/ui`, published to
    `assets/img/console/`, shown on the CONSOLE page.
  - **The landing recording and its poster** — `npm run demo` in the same
    place, published to `assets/video/`, shown on the LANDING page.
- **The five views are toured in ONE place**, the Console page. The landing page
  shows the recording instead — a still cannot show work arriving and being
  answered.
- **The recording carries no text of its own.** No caption, no title card. What
  each beat shows is the page's words, beside it.
- **`CHANGELOG.md` AND `testing.md` ARE REFERENCE PAGES, NOT SITE PAGES**, and
  both were published once. Neither is adopter-facing: the changelog is a
  technical record of chart versions, and testing is CONTRIBUTOR material —
  what a change's `tasks.md` must declare, what gates a pull request, how to
  run each tier. `installation.md` links the changelog on the forge, exactly as
  `index.md` links `concepts.md` and `contracts.md`.
  - **The sidebar was the only way to either of them.** Nothing on the site
    linked `testing.md` at all, and a nav group is not a reason for a page to
    exist.
  - **A file with no front matter is copied VERBATIM, so its Liquid stops
    being evaluated.** The changelog's four archive links were
    `{% raw %}{{ '/changelog/…' | relative_url }}{% endraw %}` and became
    ordinary relative paths in the same edit — left alone they would have
    rendered as literal braces.
- **Every other `docs/*.md` is a reference page, not a site page.** They carry
  no front matter, so Jekyll copies them verbatim. Do not add front matter, headings
  or navigation entries to them — publishing one is its own change.
  - **`contracts/runtime.md`, `contracts/channel-adapter.md` and
    `contracts/signal-adapter.md` all took that change.** Each is a
    per-extension-point contract rewritten to a versioned spec, so each
    carries front matter and a "Specifications" nav entry — see
    `.claude/site.md`.
- **`crds/<kind>.md` is one page per CRD, its blocks GENERATED.** Hand prose
  around `crd-example` and `crd-fields` blocks that
  `.github/scripts/docs-generate.py` writes from `chart/crds/`. The page set
  is CHECKED both directions, `ControlPlaneProbe` excluded by name as
  scaffolding. `cr-reference.md` is deleted — these pages replaced it.
  - **The page alone must be enough to write the CR.** `crd-fields` unrolls
    nested shapes as dotted paths, each enum and default on its row, and a
    value vocabulary the schema cannot state (filterable labels, an opaque
    `config`'s shape) is said in the page's hand prose.
  - **The spec page is the single source of truth for a kind's fields.**
    Another page needing field detail references `crds/<kind>.md` rather
    than restating it — `concepts.md` keeps the model, never the field list.
  - **The `yaml` blocks in `guides/` come from the same run** — the resource
    templates from the CRDs, the worked examples from `helm template`.
  - **What a BUNDLE RENDERS comes from the same run** —
    `<!-- generated: renders bundle=<subchart> -->` fills a table with a row per
    component, attributed by rendering the chart with that component off and on
    and diffing the objects. The bundle is named by its SUBCHART DIRECTORY.
  - **A STRUCT'S JSON SHAPE comes from the same run** —
    `<!-- generated: struct-table file=<path> struct=<name> -->` fills a
    Field/Type/Required/Description table from one Go struct's json-tagged
    fields and doc comments. `contracts/runtime.md` carries one of these
    per wire shape it documents — work unit, completion report, and each
    nested telemetry struct. Scope is deliberately narrow — a single-line
    `Name Type` + json tag, no embedding — so `--check` fails loudly on a
    shape it cannot read rather than silently skipping a field.
  - **A page declares what it wants in an HTML comment**
    (`<!-- generated: … -->`) and the generator fills the block beneath it. CI
    regenerates everything and FAILS on a difference, which is the only thing
    that stops a committed generated file rotting.
  - **The generator owns what is rendered. The page owns what it means.** A
    generated table states objects. Which one is conditional, which account
    carries which grant, and why a component exists at all are the prose around
    the block — write them there, or the next regeneration deletes them.

**Adding a page is the markdown file plus ONE line in `_data/nav.yml`**, and the
page DECLARES its own `permalink`. No permalink style is configured, and the
sidebar marks the current entry by comparing URLs.

## `CHANGELOG.md`

Migration guides for every breaking change. The ONLY place upgrade steps live.

### Format: Keep a Changelog 1.1.0

Follows <https://keepachangelog.com/en/1.1.0/>. Binding, not a suggestion:

- **Newest first.** Unreleased at the top, then versions descending.
- **One `##` heading per version**, `## [<version>] — <YYYY-MM-DD>`.
  - Usually a CHART version, with the image tags it ships named in the entry.
  - A release that bumps ONE component and no chart gets its own heading, named
    for it — `## [console 0.15.9]`.
- **One heading per version, not per change.** Two things shipped in one chart
  version are one entry with two bullets, never two headings.
- **Group changes under the six `###` types**, in this order, omitting empty
  ones: `Added` · `Changed` · `Deprecated` · `Removed` · `Fixed` · `Security`.
- **A breaking change is marked in its entry**, not given a type of its own.
- **Upgrade steps belong to the version that needs them**, as a `### Upgrade`
  block after the change types.

The old shape — one `## Unreleased` holding thirty `###` version headings — is
what this replaces. It made every released version look unreleased and left the
type of each change unstated.

### Length: ten versions, then archive

`CHANGELOG.md` holds the **ten most recent versions** and nothing older.

- **Older entries move to `changelog/CHANGELOG-<range>.md`**, VERBATIM. They are
  already in this format when they get there, so moving one is a file move and
  nothing else.
- **An `## Older versions` section at the FOOT** of `CHANGELOG.md` links each
  archive file and the version range it covers.
- **Archives are append-only.** Moving an entry never edits it — a migration
  guide someone is following must not change under them.
- **Trim when the eleventh version lands**, as part of that release, never as a
  separate tidy-up.

Ten because a reader upgrading skips at most a few versions, and a 2000-line
file is one nobody scrolls.

## Writing: structure over prose

Everything here is written to be SCANNED. The markdown is the structure.

- **Structure first.** A procedure is NUMBERED STEPS. A mapping is a TABLE. A set
  is BULLETS. The claim a page rests on is a callout. *A paragraph that
  enumerates is a list that has not been written yet.*
- **Short sentences, one idea each.** Three clauses is three sentences. If it has
  to be read twice, it is wrong.
- **NO SEMICOLONS.** A `;` is a full stop that lost its nerve — the tell of a
  sentence that should have been two. Forbidden whatever the grammar allows.
  - **THE SEMICOLON IS THE SYMPTOM, AND THE FULL STOP IS NOT THE CURE.**
    Swapping one for the other keeps the two crammed thoughts and just makes
    them choppier. Ask which structure the sentence wanted — usually a list or
    a table — and write that.
  - **ONE THOUGHT PER SENTENCE, NOT ONE CLAUSE.** Pulling a single thought in
    half reads as badly as cramming two together: "removes the workloads. It
    leaves the CRDs" hides the contrast that "removes the workloads but leaves
    the CRDs" states. A sentence carrying one idea in three clauses is finished
    as it is.
  - **The tell of overcorrecting is a verbless fragment** — "Two volumes.",
    "It is below." Both were shipped on `installation.md` by applying the rule
    above mechanically, and both had to be written again.
- **Small paragraphs.** Past about three lines it stops being read.
- **Emphasise the load-bearing phrase**, not the sentence around it. Everything
  bold means nothing bold.
- **Cut what earns nothing.** Reasoning belongs in the reference page that owns
  it, in the root `CLAUDE.md`, or in the commit message.

**The failure mode is recognisable and has been shipped here more than once:**
long compound sentences, every point explained twice, nothing scannable — prose
doing a table's job.

Reference pages may be dense. A page an adopter meets first may not.

The binding statement of the shape rules is at the foot of this file. It is
quoted verbatim and is not paraphrased anywhere.

## Commands: every block is BOTH platforms

An adopter on Windows must not have to translate. Every command block gives a
**PowerShell** and a **Linux/macOS** version, and the theme renders them as tabs:

````markdown
```sh
kubectl -n agent-ops get secret x -o jsonpath='{.data.token}' | base64 -d
```

```powershell
kubectl -n agent-ops get secret x -o jsonpath='{.data.token}' | base64 -d
```
````

- **Write the two fences ADJACENT** and the theme pairs them — `sh` first, then
  `powershell`.
- **The page carries no markup and no tab widget.** It names the shell with the
  fence language, exactly as it names a card with `{: .ao-cards}`.
- **Give both fences even where the command is byte-identical.** A reader on
  Windows should never have to wonder.
- **ONLY SHELL LANGUAGES PAIR.** `tabs.js` groups `sh`/`bash`/`shell`/`zsh` and
  `powershell`, nothing else. A `yaml` block copied into a `powershell` fence
  never becomes a tab, so the page silently renders the same snippet twice —
  `installation.md` shipped exactly that.

What actually differs: line continuations (`\` vs a backtick), variable
assignment, and quoting around JSON.

## Components a page may name

A page needing more than prose NAMES a component with a **kramdown attribute
list**. The page names the class, the theme draws it. No `<div>`, no inline
style, no script in a page.

| Attribute | Renders |
|---|---|
| `{: .ao-cards}` | a two-column card grid, stated not derived. An odd count leaves the last card at normal width |
| `{: .ao-callout}` | a blockquote that EMPHASISES. The plain one is an ASIDE in `--ao-text-subtle`, so rendering a load-bearing claim in it puts a footnote where the weight belongs |
| `{: .ao-tabs}` | a list becomes tabbed panels, each item's leading bold phrase the label. With no script it stays the labelled list, so every word and image lives in the page |
| `{: .ao-icon-*}` | a kind's default icon on a card title, class named for the contract's own kebab kind name (`.ao-icon-agent-runtime`, `.ao-icon-mcp-toolset`), copied from the console |
| `{: .ao-diagram}` | an exported drawing inside a panel. Below the measure it scrolls in its own frame rather than shrinking its labels. The landing page shows none — its model is the readme-flow picture in the tab strip |
| `{: .ao-demo}` | on a LINK whose target is a recording and whose content is the poster image, it becomes a player. With no script it stays the poster, linking to the file |
| `{: .ao-chipsets}` | a list of GROUPS becomes labelled chip rows — each item's leading bold phrase is the label, its nested list the chips. A chip may carry an ordinary markdown image, and the PAGE names that file. With no CSS it stays a labelled list of names |
| `{: .ao-actions}` | a list of LINKS becomes the hero's actions, under the page's opening sentence. Two at most — what a convinced reader does next, and what a nearly-convinced one does. The first is solid, the second quiet |
| `{: .ao-claims}` | a list becomes claim chips under the page's opening sentence. A claim may carry a mark the PAGE names. **THE LANDING PAGE USES NONE** — six of them bracketed the drawing and were what a reader met before the product |
| `{: .ao-areas}` | a two-column table of areas of use, the left column a name and its mark, the right what happens there. Below the measure the two columns become two lines |
| `{: .ao-console-strip}` | a blockquote becomes the full-width strip under that table — a mark, one lead line, one paragraph and a list of tags |
| `next:` in front matter | the what-next card (eyebrow / title / body / url) at the foot of the on-this-page rail. A page declaring none gets no card |

**`lede:`, `eyebrows:` and `stats:` are GONE, and so is the stat-icon include.**
The landing page's opening is now the page's own content, in the order the page
writes it, and `home.html` places one `<h1>` and nothing else.

- **The counts went because they answer a question a first-time reader has not
  asked**, in the position where they are deciding whether the product is for
  them at all. Such counts belong on the reference pages that own them.
- **The standfirst went because the page explained itself twice** before showing
  anything, and the panel set immediately below states the model in full.

**FRONT MATTER is the other half of that division.** Every word is the page's,
and the include only places it.

Content never moves into `_includes/` or `_data/` to get a look.

### Images and marks

- **Integration marks live in `assets/img/logos/`**, committed unaltered from
  each project's own source with their terms in that directory's README.
  - **The PAGE names each file.** A vendor list in `agentops.css` would be
    product knowledge in the theme.
  - **Never repaint one to fit the palette.** A mark that does not read on a
    ground is dropped instead.
- **An `<img>`-loaded SVG is parsed STRICTLY.** XML forbids a double hyphen
  inside a comment, so a comment mentioning a `--custom-property` makes the
  whole mark fail to render — silently, as blank space with `naturalWidth` 0.
  Check that before blaming the CSS.
- **A themed asset is named ONCE.** A page writes the `-light` file and nothing
  else.
  - `assets/js/themed.js` rewrites it to `-dark` from the resolved theme —
    screenshot, diagram, recording and poster alike, and a link in a panel as
    well as an image.
  - **It is ONE resolver on purpose.** The strip and the player both register
    with it, because two painters watching one `data-theme` would leave one
    asset on the wrong variant after a toggle.
  - A page that named both would be carrying theme knowledge.
- **A published image carries its own ground**, never a transparent one that
  borrows the page's canvas. The rewrite is a DEFERRED script, so the light file
  is on the page before it runs — and on a dark page a transparent light export
  is not a mismatched colour, it is invisible ink.

## Tables

- **Code never wraps in a table.** `table-layout: auto` will break
  `persistence.context.storageClassName` across lines to save pixels, inventing
  a key that does not exist. The stylesheet forbids it, so the column widens
  instead.
- **Watch the last column.** Two long code values in a three-column table crush
  the description to two words a line. When that happens the table is the wrong
  shape — use two columns, or a values snippet.
- **Give every table a header row.** A headerless table renders as an empty
  strip and reads as a rendering accident.

## Before calling a page done

**CHECK IT, do not remember it.** These rules were written and then broken on the
very next page, twice, and caught each time by the reader rather than the writer.

**1. The prose rules, mechanically.** Silence is the pass.

```sh
awk 'FNR==1{fm=0;b=0;n=0}
     /^---$/{fm=!fm;next} fm{next} /^```/{b=!b;next} b{next}
     {t=$0; gsub(/`[^`]*`/,"",t); gsub(/&[a-z]+;/,"",t)
      if (t ~ /;/) printf "%s:%d SEMICOLON\n", FILENAME, FNR}
     /^\|/||/^[0-9]+\./||/^[-*] /||/^ /||/^>/{next}
     /^$/{if(n>45)printf "%s:%d LONG PARAGRAPH (%d words)\n",FILENAME,s,n;n=0;next}
     {if(n==0)s=FNR;n+=NF}' $(ls docs/*.md docs/crds/*.md docs/guides/*.md)
```

**No page is excluded.** A generated table cell trims its sentence at the
first semicolon, so a CRD doc comment's `;` never reaches a page — the full
sentence stays in `platform/manager/api/v1alpha1/` where it is Go's.

**This file is the only place it is written out.** The root `CLAUDE.md` used to
carry a second copy, and the two drifted — one was fixed and the other was not.

**2. Build it and LOOK.** Not optional — the squeezed column, the wrapped key
and the headerless table were all invisible until rendered.

```sh
OUT=~/.cache/agentops-docs-site; rm -rf $OUT; mkdir -p $OUT
docker run --rm -v "$PWD/docs":/src -v "$OUT":/out -w /src -e JEKYLL_ENV=production \
  jekyll/jekyll:4 sh -c 'gem install jekyll-default-layout jekyll-seo-tag \
    jekyll-sitemap --no-document -q >/dev/null 2>&1; jekyll build -d /out --quiet'
```

Three details, each of which cost a round:

- **The image ships no Pages plugins.** `jekyll-default-layout` is the one the
  build dies without, and it must be installed as ROOT — so do not pass `-u`.
- **Serve it over HTTP, not `file://`.** `_config.yml` sets a `baseurl`, so the
  absolute asset paths only resolve under `/agent-ops-operator/`. Symlink the
  output to that name and `python3 -m http.server`.
- **The output must live under `$HOME`.** A VM-backed daemon (Rancher Desktop)
  does not mount `/tmp`, so a bind mount there is silently empty.

**3. Check what a screenshot cannot show.** Anchors, table shape and horizontal
overflow are per-page facts a glance at the top of the page misses. Assert them
in the browser rather than reading for them.

**The browser is already here** — `platform/console/ui/node_modules/playwright-core`,
with its Chromium in `~/.cache/ms-playwright`. Drive it from a script and assert
`document.documentElement.scrollWidth > clientWidth` per page, in BOTH
`colorScheme`s. Nothing needs installing.

- **Serve the build first.** `_config.yml` sets a `baseurl`, so symlink the
  output to `agent-ops-operator/` and `python3 -m http.server`.
- **Rebuilding while that server runs serves a HALF-WRITTEN site**, and every
  asset then 404s. It reads as a broken page rather than a race — stop the
  server, rebuild, start it again.

## Authoring rules (binding)

The shape rules, stated once and quoted, never paraphrased — see
`.claude/rules/writing.md`:

    Concise + LLM-optimized. Cut filler, marketing tone, preambles. Every sentence earns its tokens.
    Structure over prose:
    Steps → numbered list.
    Choices / mappings → table.
    "X means Y" → **X.** Y on its own line.
    Multi-rule bullet → parent + sub-bullets, one rule per line.
    Prose paragraph stating > 2 rules → restructure.
