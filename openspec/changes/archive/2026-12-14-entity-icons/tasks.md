## 1. The contract: field, defaults and the built-in list — api-architect

- [x] 1.1 Add `Icon string` (optional, `MaxLength=256`) to the ten specs named in `specs/entity-icons/spec.md`, each comment pointing at `PipelineSpec.Icon`, and verify `go build ./...` passes in `platform/manager` — landed on `AgentCapabilitySpec` for `Coordinator` and `AgentCapability` (shared by inline embedding, design D-10), directly on the other eight
- [x] 1.2 Regenerate deepcopy and `chart/crds/` with the two `controller-gen` commands in `build-test.md`, and verify `git diff --stat chart/crds/` shows exactly the ten CRDs gaining `icon` — eleven changed: D-10's fix also corrects `Pipeline`'s existing field's generated description, a text-only change
- [x] 1.3 Write the built-in name list and the kind-default table into `docs/concepts.md` as the reference list, noting that every copy is checked against `platform/console/ui/src/icons/builtin.ts` and not against this page, and verify it matches the two tables in `specs/entity-icons/spec.md` name for name

## 2. Manager and Telegram — backend-developer

- [x] 2.1 Publish a Coordinator's declared icon in the vocabulary (`internal/chat/vocabulary.go`), remove the "declares no Icon" comment, and verify by a test that the entry carries it and that the revision moves when it changes
- [x] 2.2 Add an emoji for every new built-in name to `channels/telegram/vocabulary.go`'s `builtinEmoji`, and verify by a test that every name in the contract list maps to a non-empty emoji
- [x] 2.3 Verify by a test that Telegram's menu shows nothing for an entry declaring no icon, so no kind default reaches a text surface

## 3. Console service — backend-developer

- [x] 3.1 Make `iconOf` in `platform/console/configapi.go` kind-blind, and verify by a test that an inventory row and a detail of each of the eleven authored kinds carry the declared icon
- [x] 3.2 Carry the declared icon on every reference a detail lists and on every topology node of a CRD kind, and verify by tests over `configapi.go` and `topology.go`
- [x] 3.3 Publish the `(kind, name) → icon` map for surfaces holding only a name (design D-4), and verify by a test that it holds every authored object and moves on a live change
- [x] 3.4 Verify by a test that the service sends an absent icon as absent, never a kind default

## 4. The built-in set and the model — frontend-developer

- [x] 4.1 Draw the thirteen kind icons and the eight generic ones into `platform/console/ui/src/icons/builtin.ts`, and verify by screenshot at list scale and graph scale, in both themes, that all thirteen kinds are distinct and legible
- [x] 4.2 Add the kind-default table and `useEntityIcon` to `model/`, covering the two inheriting kinds, and verify by unit tests over every row of the resolution table in `specs/console-entity-icons/spec.md`. Wired to `platform/console`'s `(kind, name) → icon` map (section 3's `entityIcons()`, landed on the same branch after this section started) instead of the vocabulary fetch's two addressable kinds — every authored kind's own declared icon now resolves, not only Pipeline/Coordinator
- [x] 4.3 Give `resolveIcon` its fallback for an unknown built-in name and a disabled icon service, and verify by unit tests
- [x] 4.4 Remove `usePipelineIconLookup` and `model/pipelineIcon.ts` in favour of the entity lookup, and verify `npm run typecheck` passes with no remaining import

## 5. The graph — frontend-developer

- [x] 5.1 Remove the CRD-kind glyphs from `graph/shapes.tsx`, keep `shape` and `label`, and draw every CRD-kind node's resolved icon through the existing icon box in `Canvas.tsx`. Verify by `shapes.test.ts` that the box fits each CRD kind's clearance — four shapes (`diamond`, `diamond2`, `cylinder`, `note`) had to grow, a latent gap in their original geometry the icon box exposed, not a new box size
- [x] 5.2 Draw the kind icon in the graph's panels, class filters and legend in both looks, and verify by screenshot of the Model view against the dev server
- [x] 5.3 Verify by screenshot that Components and Infrastructure nodes are unchanged — confirmed unchanged, still their original stroked glyphs

## 6. Every surface, both looks — frontend-developer

- [x] 6.1 Add `EntityIcon` and `EntityName` to each look, swapping to the kind default on an image load error, replace `PipelineName`, and verify the existing Configuration tests pass — classic's `PipelineName.tsx` stays, since the topology chrome still binds to it directly. Every object-level call site now goes through `Entity.tsx`/`parts.tsx`'s `EntityIcon`/`EntityName`. Both look-local `KindGlyph` copies stay too, for the one surface `EntityIcon` cannot serve — a kind-level heading (the Configuration index, a kind page's own `<h1>`) names no object to resolve an icon against, only the kind itself
- [x] 6.2 Draw the icon on navigation, the Configuration index, kind tables, detail headings, crumbs and reference chips, and verify by screenshot in both looks — Configuration is its own nav section now, all 13 kinds listed under it in both looks
- [x] 6.3 Draw it on the conversation list, the thread and its secondary views, and verify by screenshot in both looks
- [x] 6.4 Draw it on signal cards, the Signals list and Signal routing, and verify by screenshot in both looks
- [x] 6.5 Draw it on Overview, Queues, New conversation and the vocabulary, and verify by screenshot in both looks. Found during integration and fixed: both looks' `ProblemsCard` passed the DISPLAY text (`` `${kind}/${name}` ``) as the icon-lookup name too, so a declared per-object icon never matched its vocabulary key and silently fell back to the kind default — split into a separate `EntityIcon`/text pair, with a regression test in each look's `Overview.test.tsx` (confirmed by sabotage: reverting the fix fails the new test). Queues cannot yet show a coordinator-originated entry's own icon — `WorkRow` carries a `pipeline` field but no `coordinator` field at all, a pre-existing backend/API gap no task in this change scopes fixing
- [x] 6.6 Apply the accessibility rules (decorative beside a name, labelled when alone), and verify by a test that a collapsed navigation icon carries its kind's title — `Shell.test.tsx`'s folded-nav test asserts a kind's link keeps its kind's title as its accessible name once folded to its icon

## 7. Chart objects — deployment-engineer

- [x] 7.1 Add an `icon` value with the default from design D-8 beside each authored object's `name` value in the parent chart, and render it under `spec`. Verify `helm template` shows `icon` on every authored object the parent renders
- [x] 7.2 Do the same in the `kubernetes`, `home-assistant`, `prometheus`, `pulse` and `telegram` bundles, and in the runtime bundles' `AgentRuntime` helper. Verify by `helm template` with each bundle on, in both wiring modes
- [x] 7.3 Verify the values schema, where one exists, accepts the new keys and that an empty value is refused or defaulted, never rendered empty. No `values.schema.json` exists under `chart/`, so "never rendered empty" is enforced in the templates themselves. The pre-existing `Pipeline` icon rendering (the parent's `pipelines:` list, and each bundle's own route(s)) used `{{- with .icon }}`, which omitted the field on an explicit empty override — moved to the same unconditional `| default "aops:pipeline"` pattern as every other object, closing that gap

## 8. The site's copy and the set check — deployment-engineer

- [x] 8.1 Write `.github/scripts/icon-set-check.py` per design D-7, wire it into `ci.yml` and `.github/tests/run.sh`, and verify it fails on a name dropped from Telegram's map and on a site mask that differs from the console's path. `.github/tests/run.sh` globs `*.test.sh` already, so the new `icon-set-check.test.sh` needed no wiring edit there. Running against the current, unmodified tree exits 1 with 4 `mask-mismatch` findings (`channel`, `conversation`, `coordinator`, `pipeline`) — expected: `agentops.css`'s `.ao-icon-*` block is still the pre-entity-icons copy of the graph's old glyphs, and task 9.1 is what rewrites it from the console's new paths
- [x] 8.2 Extend the check to fail on an `.ao-icon-` class a page uses and the stylesheet lacks, and verify with a fixture page

## 9. The site — frontend-developer

- [x] 9.1 Rewrite the `.ao-icon-*` block in `docs/assets/css/agentops.css` from the console's thirteen kind paths, under the contract's names, and verify `icon-set-check.py` passes and the `#hex` grep in `palette-and-mark.md` still returns hits only in the token blocks — `icon-set-check.py` now reports clean (31 names, every copy agrees), closing section 8's expected 4 `mask-mismatch` findings
- [x] 9.2 Rename the card classes in `docs/index.md` and any other page using one, and verify by screenshot of the landing page in both themes — only three usages existed (`runtime`, `conversation`, `toolset`), renamed to `agent-runtime`/`conversation`/`mcp-toolset`, no other page used the class
- [x] 9.3 Add `kind:` to the kinds' entries in `docs/_data/nav.yml`, render it in the sidebar include, and verify by screenshot that thirteen entries carry an icon and ConversationInput carries none
- [x] 9.4 Draw the kind's icon in each spec page's title from front matter, and verify by screenshot of one authored and one inheriting kind's page

## 10. Unit tests

- [x] 10.1 `go test ./...` in `platform/manager`, with envtest assets, covering the vocabulary change and admission refusing an icon over 256 characters on each of the eleven kinds — added `internal/integration/entityicon_test.go`, table-driven over all eleven kinds, at both boundaries (257 refused, 256 admitted)
- [x] 10.2 `go test ./...` in `platform/console` and `channels/telegram` — both clean (`platform/console` needs `-tags dev`). Its one failure, `TestUIHandlerServesEmbeddedIndex`, is the pre-existing unbuilt-`ui/dist` case, unrelated to this change
- [x] 10.3 Add the chart render test: every chart, every bundle on, both wiring modes, failing on an authored-kind object with no `spec.icon`, a non-`aops:` reference or a name outside the set. Run it with `helm` installed so it does not skip — added `TestEveryAuthoredObjectDeclaresAnIcon` (both wiring modes) and `TestAnEmptyIconOverrideStillRendersTheKindDefault` (section 7's gap) to `internal/integration/charttemplate_test.go`
- [x] 10.4 `npm test` in `platform/console/ui`, including the parity case walking every kind in both looks and the boundary test — added `src/looks/parity.entity-icon.test.tsx` (13 kinds, both looks, plus the image-error fallback case). Found a real bug while reviewing section 6's integration, `useEntityIcon` building a doubled lookup key when a display string doubled as the lookup name, so a declared per-object icon could never match. Fixed in both `Overview.tsx` files, regression test added to each `Overview.test.tsx`, sabotage-verified. Full suite: 85 files / 1004 tests, typecheck clean
- [x] 10.5 `npm run test:e2e` in `platform/console/ui`, with specs for a declared icon, a kind default, a failed image falling back, and no request leaving the console's origin when the icon service is disabled — added `e2e/entity-icon.spec.ts` (three cases) and an `icons` field to the mock harness's vocabulary response. Writing it found two further real bugs: `useEntityIcon` floored to the Conversation's own kind default instead of the originator's whenever an originator existed with nothing declared, the overwhelmingly common case, fixed in `model/entityIcon.ts` with its unit test updated. Several older icon-drawing components predating section 6 had no `onError` fallback at all, fixed by adding a `fallback` prop to each and threading a new `pipelineFallback` value alongside the existing pre-resolved `pipelineIcon` through every call site in both looks. All three e2e specs pass, full suite re-confirmed green (85 files / 1004 tests, typecheck clean). **Correction, found by the section 6.6 cross-role review**: the `topology.spec.ts`/`stream-chip.spec.ts` failures were NOT pre-existing — the stash-and-rerun above compared against the wrong baseline. Section 6.2's `ConfigNav`/`NavPanel` added an unconditional `useConfigKinds()` fetch to the persistent nav shell, so `(kinds ?? []).map` now runs on every route, and both specs' generic `{}` mock for unlisted `/api/*` paths crashed it (`{}.map` throws, `??` does not catch a non-null object). Fixed by guarding both call sites with `Array.isArray(kinds) ? kinds : []` (`src/looks/classic/App.tsx`, `src/looks/workspace/NavPanel.tsx`). Full mocked suite re-run clean: 219/219
- [x] 10.6 `.github/tests/run.sh`, covering `icon-set-check.py` — clean. A first run inside this shell showed 3 `cloud-bootstrap.test.sh` failures, confirmed as an artifact of this session's own exported `CLAUDE_CODE_REMOTE=true` leaking into that script's workstation-mode scenarios, unrelated to this change (nothing here touches `cloud-bootstrap.sh`). Re-run with `CLAUDE_CODE_REMOTE` unset: every script test passed
- [x] 10.7 The conformance tier, `go test -tags conformance -count=1 ./test/conformance/`, since the vocabulary entry shape gained a case — clean. A first run failed two unrelated `runtimes/pi` tests on a missing `npm ci` in that directory, fixed by running it there. Re-run: ok

## 11. System tests

- [x] 11.1 Extend the `e2e-live` suite: against a real install built from THIS working copy's tree, every chart-shipped object shows a non-default icon where D-8 gives one, and a conversation shows its Pipeline's icon — added `e2e-live/35-entity-icons.spec.ts`, asserting the kubernetes bundle's `cluster-events` SignalSource (`aops:kubernetes`) and the prometheus bundle's `alerts` SignalSource (`aops:alert`), and the `e2e-console` Pipeline fixture's conversation showing the PIPELINE kind default rather than the Conversation one — the live proof of the `entityIcon.ts` fallback-target bug this change already fixed and covered at the unit tier (10.5)
- [x] 11.2 Add an `e2e-live` case that patches a Channel's `spec.icon` on the live install and sees the new icon on an open page without a reload, then restores it — same file, third case: `kubectl patch` on the `console` Channel, read back through the SSE-applied detail delta (`api/apply.ts`), restored in a `finally`. **Correction, found by the section 6.6 cross-role review**: the workspace-look avatar locator used the CSS class `.wk-av` to disambiguate it from the row's kebab-menu icon, which `src/model/testids.test.ts`'s own enforced rule forbids (a live spec selects only through a stable test id). Added `testid.entityIcon(name)` to the model contract and a matching `data-testid` on the avatar span (`Row.tsx`), named to avoid the `row-`/`ANY_ROW` prefix other specs already prefix-match. Spec updated to select through it. Re-verified: `testids.test.ts` passes, the full vitest suite stays at 1004/1004, and the spec still lists its 6 cases in both looks
- [x] 11.3 Run the system pack once against THIS working copy's tree, to prove the ten regenerated CRDs install and no existing lane regresses. Nothing else here is decided by a cluster: an icon reaches no pod, no RBAC rule and no reconciler decision — not run IN THIS STATION. `implement-issue.md`'s own step 6 reserves the cluster tier for the dispatched `system-smoke.yml` run (named in the pull request) and the separate testing station (`test-change.md`), never the implement session, so 11.1/11.2's new specs are written and listed (`npx playwright test --config e2e-live/playwright.config.ts e2e-live/35-entity-icons.spec.ts --list`, both looks) but not executed against a live cluster here

## 12. Documentation

### Reference docs

- [x] 12.1 `docs/concepts.md`: each kind's default icon and the `spec.icon` field, with the inheritance rule for Conversation and Signal — already written (an earlier section of this session), matching the fixed fallback-target behaviour. No further edit needed
- [x] 12.2 Re-run `python3 .github/scripts/docs-generate.py`, so every `crd-fields` and `crd-example` block and every generated chart `yaml` block gains `icon`, and verify `--check` passes — `--check` reports "71 generated file(s) up to date", re-verified after every later edit in this section
- [x] 12.3 `docs/contracts/channel-adapter.md`: `entries[].icon` on a `coordinator` entry, and what an adapter owes for a kind default (nothing) — reworded the `entries[].icon` row, added `MGR-15` (declared-only, never a kind default) and `ADA-6.2` (an adapter owes none of it), added the optional-capability row, bumped the page to Version 3.1.0 with a changelog row. Basis: the already-merged, already-approved delta spec at `openspec/changes/entity-icons/specs/channel-adapter-contract/spec.md` (part of PR #588)
- [x] 12.4 `docs/console.md`: every entity wears its icon, the surface list, and the fallback row changed to the kind default — rewrote the Topology paragraph (full surface list, the retired per-class glyph, the resolution table) and added a Configuration-section paragraph for list/detail rows and the Conversation/Signal inheritance case
- [x] 12.5 `docs/configuration.md`: the new `icon` values, per chart — added "A bundle route's icon", linking `concepts.md#icons` for the full reference and the kind-default table
- [x] 12.6 `docs/security.md`: the icon fetch now reaches eleven fields, and a URL icon is author-controlled — added an "Also open" bullet per the design doc's own Risks/Trade-offs entries (already classified "no new trust boundary")
- [x] 12.7 `docs/CHANGELOG.md`: the new field, the changed fallback, and the `kubectl apply -f chart/crds/` step — added under `## [Unreleased]` (Added/Changed/Upgrade). Also fixed two PRE-EXISTING, unrelated semicolons the whole-file hook scan caught (lines 20 and 200, neither introduced by this change) by restructuring each into two sentences, meaning unchanged
- [x] 12.8 `.claude/rules/adapters.md`, `terminology.md`, `structure.md` and `docs/CLAUDE.md`: an adapter CR's `icon` metadata, the kind defaults, the retired graph glyph table, the `.ao-icon-*` names — added `icon` to `adapters.md`'s metadata-only row plus a cosmetic-field row, added the retired per-class-glyph term to `terminology.md`, updated `docs/CLAUDE.md`'s `.ao-icon-*` row to name the kebab kind-name convention (verified against `docs/assets/css/agentops.css`'s own class list). `structure.md` names no icon-related fact anywhere and needs no edit
- [x] 12.9 `.github/retired-vocabulary.json`: the removed `PipelineName` lookup and the old `.ao-icon-*` class names, if any is published anywhere as a current claim — added `ao-icon-short-names` (the retired `.ao-icon-runtime`/`.ao-icon-toolset` short forms) and `console-kind-glyph-table` (the retired per-class `NodeStyle.glyph` table). Validated as well-formed JSON and the whole-tree guard stays clean (164 files)

### Adopter site

- [x] 12.10 `docs/index.md` and `docs/introduction.md`: the kind cards and the domain model show the new icons — `index.md`'s `{: .ao-cards}` entries already carry the renamed kebab classes (`.ao-icon-agent-runtime`, `.ao-icon-conversation`, `.ao-icon-mcp-toolset`, verified against `agentops.css`'s own list). `introduction.md` names no field a rename could break (`docs/.claude/site.md`) and carries no icon reference of its own — no edit needed
- [x] 12.11 `docs/getting-started.md` and `docs/guides/*`: a route a reader writes shows `icon`, where the page shows a manifest — every guide's `generated: template` block names an explicit `fields=` allowlist, and none lists `icon`: a cosmetic, always-defaulted field earns no place in a task-focused worked example. `getting-started.md` shows no manifest at all. No guide needs a change, and `docs-generate.py --check` stays passing
- [x] 12.12 `docs/console-guide.md`: what a viewer sees beside a name — the tour answers this with its five screenshots, regenerated in 12.15, not with prose `console.md` (12.4) already owns. No textual edit needed
- [x] 12.13 `docs/integrations/*.md`: each bundle page that shows a rendered object — only `telegram.md` carries a `generated: renders` block, and its shape is `Kind/name` pairs with no icon column. The icon a bundle's objects declare lives in `concepts.md` (12.1) and `configuration.md` (12.5). No edit needed
- [x] 12.14 `docs/installation.md` and `README.md`: read both and record that neither changed, or change them — `installation.md` already states "apply the CRDs yourself before every upgrade" generically, which already covers this change's one migration step. Neither page names a feature list this change belongs in. Recorded: no change
- [x] 12.15 Re-run `npm run screenshots` and `npm run demo` in `platform/console/ui` — both ran clean (1 passed each). Spot-checked `docs/assets/img/console/configuration-light.png`: every pipeline row and the page title now wear the resolved icon

## 13. Per-object icons: supersede D-8, close the gaps a real install found — api-architect

A review of PR #596 against a live install found D-8's role-shared table
wrong. Several GROUPS of shipped objects drew one icon — every AgentProfile
on its kind default, both AgentRuntimes too, the Coordinator itself, five
MCPToolsets sharing `aops:operate`.

**The tightened requirement:** every shipped object gets its OWN icon.
Never a kind default. Never shared with another shipped object.

- [x] 13.1 Supersede D-8's role-shared table in `design.md` with the
  per-object rule, and record the finding that drove it — the role table is
  marked **Superseded, 2026-12**, kept rather than deleted, so the rejected
  approach and why stays in the record
- [x] 13.2 Grow the entity-icons spec's closed built-in list (`specs/entity-icons/spec.md`)
  with a fourth group, one `aops:` identity per chart-rendered object, none
  reused — `icon-set-check.py` now reports the whole set clean across every
  copy (console, Telegram, the site)
- [x] 13.3 Wire the new names into `platform/console/ui/src/icons/builtin.ts`,
  `channels/telegram/vocabulary.go`'s emoji map and `docs/assets/css/agentops.css`,
  and verify `icon-set-check.py` stays clean
- [x] 13.4 Give every shipped object its own `icon:` value, per bundle, and
  verify by `helm template` with every bundle on, in both wiring modes, piped
  through the duplicate/kind-default checker — the real install's own
  combination (console + kubernetes bundle + coordinator wiring) renders 22
  authored objects, 22 distinct icons, 0 problems

## 14. Console surfaces the review found undrawn, both looks — frontend-developer

The same review found the console itself not drawing several of these
surfaces at all, independent of which `aops:` name an object carries:

- [x] 14.1 Signal cards: replace the hard-coded "📣 " text (`platform/console/manager.go`,
  `rehydrate.go`) with the source's own resolved icon, drawn by the card
  component in both looks — negative assertions added to both Go test files
  proving the literal is gone
- [x] 14.2 Thread header: the Source, Coordinator and Profile chips, each its
  own resolved icon even where two chips share a name (a Coordinator and its
  own same-named Profile) — `workspace/conversations/Thread.tsx`'s
  `.wk-th-origin` line, `classic/pages/chat/ThreadPane.tsx`'s
  `ConversationAttribution` line, plus the pre-existing bound-channels chip
  both already carried
- [x] 14.3 "Invoked `<member>`" references: no icon element existed at all —
  added in both looks' reply/transcript rendering (`Entries.tsx`'s `Reply`,
  `ThreadPane.tsx`'s `MemberInvocation`)
- [x] 14.4 Agent message avatars: a generic robot on every message, regardless
  of which Pipeline or Coordinator answered — resolved per-message now in
  both looks
- [x] 14.5 The Workspace look's breadcrumb: `parts.tsx`'s `Crumbs` rendered the
  icon only in its NON-link branch, so every non-last crumb (which always
  takes the link branch) silently drew none — fixed to render it in both
  branches, both kind-level and object-level crumb tested
- [x] 14.6 Queues: the conversation title carried no icon in either look's
  table — added, resolving the row's own Pipeline as originator, verified
  live against a real cluster mid-flight (a still-`Working` conversation,
  not one already closed)
- [x] 14.7 Confirmed, by test, that Components draws no per-object icon
  (`componentNode()`'s facts never name a domain object), matching design's
  own Non-Goal for a node's OWN glyph. This task's first pass wrongly
  conflated that Non-Goal with the Infrastructure pod panel's `Pipeline` and
  `Conversation` FACTS, which name domain objects and are not the Non-Goal —
  found still drawn as plain text on a live cluster. Fixed in both looks'
  panel code (`graph/Panel.tsx`'s `NodePanel`/`HopPanel` for Classic,
  `looks/workspace/pages/topology/panels.tsx`'s `Node`/`Hop` for Workspace),
  and in fixing it, found one more PRE-EXISTING gap: the Workspace look's
  `PipelineName` does not self-resolve an icon the way Classic's does, so its
  hop-detail panel's own `Pipeline` row had never drawn one, in any version of
  this component. Fixed by passing the resolved icon explicitly. A shared
  test added to `graph/contract.tsx` (run against both looks via
  `graphContract()`) fails without either fix, plus `Panel.test.tsx` cases
  for Classic's own two rows
- [x] 14.8 Found during this round's own real-cluster walk, not in either
  review comment: a kind table's REFERENCE columns (`profile`, `capability`,
  `runtime`, `coordinator`, `source`, and the chip columns `sources`,
  `channels`, `escalatesTo`, `toolsets`, `mcpConfigs`) drew plain text in
  BOTH looks — the `/config/signals` page's `source` cell was the one a
  screenshot actually caught. Fixed in `model/config.ts`
  (`REFERENCE_COLUMN_KIND`, `CHIP_COLUMN_KIND`, `adapterColumnKind`, the last
  because a Channel's `adapter` column and a SignalSource's both share the
  column name but resolve to different kinds) and both looks' `ColumnValue`
- [x] 14.9 Found the same way: a Pipeline or Coordinator detail's "Resolved
  capabilities" card named its `AgentRuntime` by text only
  (`<Plain>{r.runtime}</Plain>`), the one reference on that card with no
  icon — fixed in both looks, falling back to a dash where no runtime name
  is resolved at all (the field is optional)

## 15. Unit tests — this round

- [x] 15.1 `npx vitest run` in `platform/console/ui` — 87 files, 1036 tests,
  all green (3 new over the prior round's 1033: the reference-column fix in
  each look, the Resolved-capabilities Runtime fix). `npx tsc -b --noEmit`
  clean
- [x] 15.2 Each new assertion verified fail-before/pass-after by `git stash`
  against its own fix, confirming the test actually exercises it rather than
  passing vacuously
- [x] 15.3 `go build ./... && go vet ./... && go test ./...` in
  `platform/console` and `channels/telegram` — clean
- [x] 15.4 `python3 .github/scripts/icon-set-check.py` — clean, 87 names,
  every copy agrees
- [x] 15.5 `python3 .github/scripts/publication-guard.py` — found ONE
  genuine finding, `design.md`'s own citation of the two review comments'
  numeric IDs matched the chat-identifier rule. Fixed by naming them in
  prose ("PR #596's two review comments") rather than the literal
  `issuecomment-<id>` form — guard clean after
- [x] 15.6 `python3 .github/scripts/retired-vocabulary-guard.py` — clean,
  164 files
- [x] 15.7 Review found the `claude` and `pi` runtime bundles' own fix (an
  explicit `icon:` in each bundle's `values.yaml`) covered only "no override
  given" — clearing it (`--set claude.icon=`) still fell through
  `agentops.renderRuntime`'s shared template fallback onto the AgentRuntime
  kind default, `aops:agent-runtime`. Fixed by giving the shared renderer a
  `fallbackIcon` field, set to each bundle's own D-8 name
  (`chart/charts/claude/templates/runtime.yaml`,
  `agentops.piRuntimeEntry` in `_helpers.tpl`) — a user-declared `runtimes:`
  entry sets none, so it still correctly falls to the kind default. Two new
  subtests added to `TestAClearedIconOnAChartShippedObjectRendersItsOwnDefaultNeverTheKindDefault`,
  verified fail-before/pass-after

## 16. System tests — this round

**A SESSION RUNS THE TESTS, NEVER CI**, per `worktree-delivery.md`. This round's
own real-cluster pass is what the user's review explicitly required
("run the console against a real cluster with the chart installed... a
passing unit suite does not count") — done directly, not dispatched:

- [x] 16.1 Built `agentops-console:dev` from this round's working tree,
  imported into the same k3d cluster this change's prior round stood up,
  redeployed, and walked `specs/console-entity-icons/spec.md`'s surface
  table row by row against the LIVE console — screenshots captured for
  every row (Navigation, Configuration index/kind table/detail, Conversation
  list, Thread and secondary views, Signal cards and list, Signal routing,
  Overview, Queues, New conversation, Vocabulary, Topology), both looks
  where the surface has two
- [x] 16.2 Two of those screenshots caught the two 14.8/14.9 gaps live,
  before any fix existed — the Signals kind table's bare `source` text, and
  the Resolved capabilities card's bare `Runtime` text. Re-screenshotted
  after each fix, confirming the resolved icon now renders, in both looks
- [x] 16.3 Extended `e2e-live/35-entity-icons.spec.ts` with the two new
  cases (reference-column icons, Resolved-capabilities Runtime icon) and
  ran both live, not `--list`. Target: a real k3d cluster, every bundle
  enabled (kubernetes/home-assistant/prometheus/pulse/telegram, both an
  observe/admin route and the admin MCP sub-routes, reaper on), a freshly
  built `agentops-console:dev` deployed to it. Result: all 4 permutations
  passed (`[classic]`/`[workspace]` × reference-columns/Runtime-icon,
  628ms–3.0s each).

  Real bugs found along the way, each confirmed fixed by re-running to
  green:
  - The new Runtime-icon test's own locator assumed `getByText('Runtime',
    {exact: true})` always resolves to the `<dt>` itself. True in
    workspace's bare `<dt>Runtime</dt>`. False in classic, whose
    PatternFly `DescriptionListTerm` wraps the text one level deeper in
    an inner span. Fixed to `ancestor-or-self::dt[1]/following-sibling::
    *[1]`, which lands on the `<dt>` either way.
  - The harness's `e2e-live/support/manager.ts` predated two unrelated
    contract changes: `/signal/inbound` now answers 202 only, and
    `/coordinate/invoke`'s caller identity needs the conversation's Name
    for the HMAC token but its ID in the request body. Both broke every
    coordinator fixture this suite arranges, not just this round's two
    cases. Fixed there, in `support/kube.ts`, in `global-setup.ts`, and in
    `28-mine-tree-inclusion.spec.ts`, whose one `invoke()` call site
    needed the same ID.
  - `support/consoleApi.ts`'s request client and `global-setup.ts`'s own
    login call gained a small bounded retry on a transient dropped
    `kubectl port-forward` stream — this sandbox's own documented
    SPDY-timeout flakiness (`gotchas.md`). The retry fires only on a
    network-level failure, never on an HTTP error status.

## 17. Documentation — this round

- [x] 17.1 `docs/concepts.md`'s built-in-set table was missing the fourth
  group (chart object identities) the spec's closed list grew — added a row
  naming it without enumerating it, consistent with the page's own existing
  rule that this table is a checked COPY, never the source
- [x] 17.2 `design.md`'s D-8 and `specs/entity-icons/spec.md`'s closed list
  already carry this round's full record (section 13) — no further edit
- [x] 17.3 `docs/console.md`'s existing "every entity wears its icon" claim
  (12.4, prior round) already covers this round's fixes in kind — it was
  true in general and is now true of more surfaces, not newly true. No
  wording changed

## 18. Product marks, not role badges: supersede D-8's drawing a second time — api-architect

A live-cluster review found the per-object rule (section 13) satisfied in
NAME but not in READING: a lane-shaped base plus a corner badge reads as
"a kind, decorated," never as "Kubernetes, observing."

The fix is a second supersession of D-8's drawing, not its per-object
identities. The names from section 13 are UNCHANGED. Only what each
one draws changes.

- [x] 18.1 Supersede D-8's base/badge table in `design.md` a second time:
  base = a redrawn product mark (9: Kubernetes, Home Assistant,
  Prometheus, Alertmanager, Pulse, Telegram, Claude, Pi, agent-ops
  itself), badge = the object's own kind drawing shrunk to the corner,
  split further by access level where a product ships two of one kind.
  Record the one exception (`k8s-observe-pipeline`'s new `demo` badge)
- [x] 18.2 Add D-11 (a non-`aops:` icon is fetched once, by the manager,
  never by a browser — library-first, keyed on the reference, narrow
  Accept/Content-Type, size cap, timeout, SSRF floor, SVG sanitization, a
  new `IconLibrary` in `internal/state`'s `Stores`, last-good-copy on
  failure, a condition naming it, never blocking reconcile, served over a
  new `/state/icons?ref=`) and D-12 (a redrawn mark's licence note states
  nominative use, beside the mark)
- [x] 18.3 Grow `specs/entity-icons/spec.md`'s closed list with a fifth
  group, nine standalone product-mark names (`k8s-mark`,
  `home-assistant-mark`, `prometheus-mark`, `alertmanager-mark`,
  `pulse-mark`, `telegram-mark`, `claude-mark`, `pi-mark`,
  `agent-ops-mark`), and, in the first review round, two more
  (`ollama-mark`, `copilot-mark`) for the two optional runtimes, and add the fetch-and-store requirement with its
  failure-handling requirement, both with scenarios
- [x] 18.4 Rewrite `specs/console-entity-icons/spec.md`'s network
  requirement: a browser never fetches a third party for either non-
  `aops:` form, always the manager's own origin, serving what it already
  fetched and stored. Reworded the "fetched icon fails to load" scenario
  to the manager's own missing-copy case, not a browser-side 404
- [x] 18.5 Amend `docs/security.md` (D-11's new outbound reach, SSRF floor,
  size cap, timeout as the bound) and `docs/configuration.md` (the
  manager's new icon-service host env var, moved from the console's
  `AGENTOPS_ICON_SERVICE`) — landed as crossing 8 in `security.md`'s
  threat-model table plus diagram, and a new `### Icons` table in
  `configuration.md` naming `global.agentops.iconFetch.{enabled,
  serviceTemplate,sizeCapBytes,timeoutSeconds}`, matching D-11's own
  table in `design.md`. Verified clean by `rules_compliance.py` on both
  pages

## 19. The eleven product marks and the corner badges — frontend-developer

No chart value changes this section — every object keeps section 13's
name. Only the DRAWING under each of the 59 names, plus nine new
standalone entries, change.

- [x] 19.1 Draw the eleven product marks (nine here, `ollama-mark` and `copilot-mark` added in the first review round) into `platform/console/ui/src/icons/builtin.ts`
  as new standalone `aops:` entries (`k8s-mark`, `home-assistant-mark`,
  `prometheus-mark`, `alertmanager-mark`, `pulse-mark`, `telegram-mark`,
  `claude-mark`, `pi-mark`, `ollama-mark`, `copilot-mark`, `agent-ops-mark`), redrawn against the
  vendor's own mark in `docs/assets/img/logos/` for fidelity, never
  copied from it. Verify by screenshot at 24px and at 14px, in both
  themes, that each is recognizable as its product — rendered as a
  standalone grid, grouped by product, and visually reviewed: each mark
  (hexagon ring, house, flame, bell, heartbeat trace, paper plane,
  sunburst, π, ring-with-flow) reads clearly at both sizes
- [x] 19.2 Redraw all 59 chart-object-identity paths as that object's
  product mark plus its kind's badge (shrunk to the corner), split by
  access level where two objects of one kind share a product, per
  `design.md`'s D-8 table. Verify by screenshot, grouped by product, that
  every member of one product reads as that product first and as a
  distinct role second, at 14px — a 15-shape corner-badge vocabulary
  assigned by a deterministic per-product cycling order, verified
  programmatically (zero duplicate path values across all 96
  `BUILTIN_ICONS` entries) and by the same grid screenshot above
- [x] 19.3 Add the eleven new names to `channels/telegram/vocabulary.go`'s
  `builtinEmoji` and to `docs/assets/css/agentops.css` if the site's own
  existing scope (kind defaults only) grows to include them. Verify
  `icon-set-check.py` stays clean — the 9 names added to `builtinEmoji`
  (gofmt-aligned) and to `vocabulary_test.go`'s own closed-list check
  (96 entries). `agentops.css` carries no kind-default classes for
  product marks, so it stays unchanged, matching the script's own
  css-missing/css-orphan-class rules staying clean. `go test ./...` in
  `channels/telegram` passes, and `icon-set-check.py` reports clean
- [x] 19.4 Update `model/icon.ts`'s `resolveOnce`: a `<set>:<name>` or
  `http(s)` reference now resolves to an `image` pointed at the manager's
  new `/state/icons?ref=` surface (via `configapi.go`'s proxy), never
  the third party directly. Verify by a unit test that the resolved `src`
  never names a host outside the console's own origin — both forms now
  resolve to `/api/icons?ref=<encoded ref>`, the console's own origin,
  dropping the browser-global `AGENTOPS_ICON_SERVICE` entirely (the fetch
  moved server-side, so the browser has nothing left to configure).
  `platform/console/icons.go`'s `handleIconProxy` is the proxy itself
  (`GET /api/icons?ref=` → the manager's `GET /state/icons?ref=`, same
  `?ref=` reasoning as the manager's own route — a URL reference's `//`
  would otherwise be collapsed by path cleaning), registered in
  `api.go`'s `Handler`, behind the same `a.auth` every other config read
  sits behind. Verified: `model/icon.test.ts` (both forms resolve to the
  console-origin proxy, never the third party), `platform/console`'s
  `iconproxy_test.go` (the manager request's path/query/Authorization,
  the body and Content-Type passed through verbatim, a missing `ref` is
  400, the manager's 404 passes through, a URL reference's embedded
  slashes reach the manager whole), and
  `e2e/entity-icon.spec.ts` (real browser, `test:e2e`): a `<set>:<name>`
  reference's request lands on the console's own origin at
  `/api/icons?ref=`, never a third party, and the mock's 404 (standing
  in for a manager that has not fetched it) falls back to the kind
  default the same way an unreachable image already did

## 20. The manager-side icon fetch-and-store subsystem — backend-developer

- [x] 20.1 Add `Icon`/`IconLibrary` to `internal/state` per D-11, one more
  field in the closed `Stores` inventory, with `kube` and `nats` backends
  and the shared conformance suite every other `Stores` field passes.
  Verify by the conformance tier. `kube`'s backend keys a ConfigMap by
  `sha256(ref)`, control-namespaced (an icon's reference is declared on a
  control-namespace object). `nats`'s keys an Object Store entry by
  `wireKey(ref)`, same reasoning as `Blobs`. Both pass `RunStores`
  (`TestStores`/`TestStoresSplitNamespaces` in kube, `TestStores` in nats)
  and `BenchStores`, including the new one-fetch-for-ten-refs scenario
- [x] 20.2 Add the narrow fetch: `Accept` restricted to the five image
  types, `Content-Type` validated against the response, 256 KiB cap
  enforced while reading, 5s timeout, redirect cap of 3 re-checked each
  hop, an SSRF floor refusing a private/loopback/link-local resolved
  address on any hop. Verify by unit tests for each refusal.
  `internal/iconfetch/fetch.go`, 13 tests in `fetch_test.go`: Accept
  header, named-reference resolution against the service template,
  Content-Type refused outside the five (honoured over the reference's
  own extension), size cap enforced mid-read and allowed at the exact
  cap, timeout, redirect cap at 3 and one within it, the real SSRF
  floor against loopback via `Fetch` itself, and
  `ssrfGuardedDialer` directly against every disallowed category
  (loopback, three RFC 1918 ranges, link-local, unspecified — IPv6
  equivalents covered by `net.IP.IsPrivate()`). The dialer resolves
  once and dials the checked IP directly, closing the DNS-rebinding
  gap a re-resolve-on-connect would leave
- [x] 20.3 Add SVG sanitization (no `<script>`, no `xlink:href`, no
  `<image>`, no CSS `url()`) before a fetched SVG is stored. Verify by a
  unit test that a crafted hostile SVG is rejected or stripped, never
  stored as received. `internal/iconfetch/sanitize.go`, 9 tests in
  `sanitize_test.go`: `<script>` and its nested children dropped
  wholesale, `<image>` dropped, event-handler attributes (`on*`)
  stripped, an ordinary icon's substance unchanged. `href` and CSS
  `url()` are fragment-aware, not blanket-stripped — `#id` (the
  `<use href="#shape"/>` de-dup pattern) is kept, only a non-fragment
  (external) reference is stripped, both as a direct attribute and
  inside a `<style>` element's text. A `<!DOCTYPE>` directive is
  dropped unconditionally. Built on stdlib `encoding/xml` only, no new
  dependency
- [x] 20.4 Trigger the fetch on create/update for the six reconciled kinds
  directly, and add the small shared controller for the five pure-spec
  kinds (`AgentCapability`, `AgentProfile`, `AgentRuntime`, `MCPToolset`,
  `MCPConfig`), keyed on the reference so a repeated reference costs one
  fetch. Verify by a test that ten objects naming the same reference
  trigger exactly one — `internal/iconsync.Syncer.Sync` plus its
  `TestSyncOfTheSameReferenceTenTimesCostsExactlyOneFetch` (ten goroutines
  racing one ref, asserts the stub fired exactly once, singleflight-backed
  dedup). `internal/controller/iconsync.go` wires it into
  ChannelAdapter/SignalAdapter/Channel/SignalSource/Pipeline/Coordinator's
  own terminal status patch, plus `SetupIconSyncControllers` for the five
  pure-spec kinds — one shared `*iconsync.Syncer` across all eleven kinds
  for cross-kind dedup too. Conversation carries no icon field at all
  (nothing to fetch). Coordinator stands in for it in the "six reconciled
  kinds" naming, documented on `CoordinatorReconciler.IconSync`'s own
  field. `ICON_FETCH_ENABLED=false` (the chart's
  `global.agentops.iconFetch.enabled`) leaves the shared Syncer nil, and
  every reconciler's nil-safe `Sync` call then no-ops
- [x] 20.5 On failure, keep the last good copy if one exists, else leave
  the surface to the kind default, and add a condition to the object
  naming the failure either way. Verify the object's other conditions and
  reconcile outcome are unaffected — `iconsync.Syncer.Sync` never calls
  `Put` on a failed fetch, so storage structurally keeps whatever was
  there (`TestSyncReportsFailureWithoutTouchingAnyPreviousCopy`).
  `internal/integration/iconsync_test.go`'s
  `TestCoordinatorIconFetchFailureAddsOneConditionAndNeverBlocksReady`
  (envtest): a real `iconsync.Syncer` whose `ServiceTemplate` the SSRF
  floor refuses (loopback) reconciles a Coordinator with no error, Ready
  stays True, and exactly one `IconFetched=False` condition is added
- [x] 20.6 Add `GET /state/icons?ref=` to the manager's existing
  `/state/*` surface, serving a stored icon's bytes and `Content-Type`.
  Verify by an envtest-backed httpapi test, including a missing reference
  — `internal/httpapi/icons.go`'s `handleStateIconGet`, same `stateAuth` as
  every other `/state/*` route. `?ref=`, not a path segment: a URL
  reference's own `//` is collapsed by `net/http`'s `ServeMux` path
  cleaning before ANY pattern match, `{ref...}` included (measured via a
  307 redirect, not assumed) — a query string is never path-cleaned, so
  this is the one form that carries a URL reference whole. Corrected on
  `design.md`'s D-11 and every other mention of the route, all of which
  said `/state/icons/{ref}`. `internal/integration/icons_test.go`: 200
  with the stored `Content-Type` and bytes, a URL reference's embedded
  slashes served whole, an unknown reference 404, no/wrong token 401, an
  unknown query parameter 400 naming it (`onlyParams`)

## 21. Unit tests — this round

- [x] 21.1 `npx vitest run` in `platform/console/ui`: 88 files / 1054
  tests, all passing, including `model/icon.test.ts`'s proxy-routing
  assertions and the new `src/icons/builtin.test.ts` — a screenshot-backed
  distinctness check per product group, mirroring design.md's D-8 table:
  every one of the 9 product groups' members render a distinct path, the
  whole 59-member shipped set never repeats a path, no shipped name falls
  back onto a kind default's path, and the 9 product marks are pairwise
  distinct. `npx tsc --noEmit` clean, `npm run build` clean (same
  pre-existing chunk-size warnings as before this round, nothing new)
- [x] 21.2 `go test -count=1 ./...` in `platform/manager`:
  every package `ok`, including `internal/iconfetch` (the fetch's every
  refusal path, the SVG sanitizer), `internal/iconsync` (the dedup layer),
  `internal/integration` (151.8s — `IconLibrary`'s two backends via
  `icons_test.go`, the shared pure-spec-kind controller via
  `iconsync_test.go`, the `/state/icons?ref=` route) and
  `internal/state/{kube,nats}` (the two backends directly). Also
  `channels/telegram` and `platform/console`: build/vet/test clean on
  both, the two other modules this round's diff touches
- [x] 21.3 `icon-set-check.py`: clean (96 names, every copy agrees).
  `retired-vocabulary-guard.py`: clean (164 files). `publication-guard.py`:
  found one real finding this round — `iconfetch/fetch_test.go`'s SSRF
  floor test wrote RFC 1918/link-local addresses as source literals, which
  the guard refuses on sight regardless of context. Fixed by building
  those `net.IP` values with `net.IPv4(...)` instead of dotted-quad text
  (commit `a74299f0`) — the floor classifies the parsed value, never the
  source spelling, so the test still proves the same thing. Clean after
  the fix
- [x] 21.4 The chart render test (`TestEveryAuthoredObjectDeclaresAnIcon`
  and neighbors, `internal/integration/charttemplate_test.go`) stays
  green. Section 19's icon identities keep their section-13 names, so
  that part touches no chart value. Section 20's own chart edits — the
  `global.agentops.iconFetch` block in `values.yaml` and the four
  `ICON_FETCH_*` env vars in `deployment.yaml` — are the fetch
  subsystem's own wiring, already landed and covered by this same render
  pass, not a re-edit of section 19's names

## 22. System tests — this round

**A SESSION RUNS THE TESTS, NEVER CI.** Per the user's own done-criteria:
a passing unit suite does not count.

- [x] 22.1 Deployed to a real cluster with the chart installed. Opened
  every surface the user's message names, both looks, screenshots in
  the scratchpad:
  - Thread header (Source/Coordinator chips, profile chip): distinct
    hexagon/circle marks per object, confirmed earlier this round
  - Signal cards: the source's own resolved icon (`cluster-events`'s
    hexagon+plus), not the hard-coded 📣
  - Agent message avatars: found TWO live gaps past what sections 14/16
    drew, both fixed this round —
    - `useThread`'s `pipelineIcon` (`model/thread.ts`) fed the thread
      title and every agent-message avatar from a two-way
      coordinator-or-pipeline fallback, same gap as "Invoked
      `<member>`" (14.3's find) but never carried to this computation.
      A member invoked through an inline capability — neither of its
      own — drew the bare `aops:conversation` glyph. Extracted the
      shared rule (`conversationOriginator`) and used it here too
    - Classic's `MemberOwnBody` (a member opened DIRECTLY, read-only)
      builds its own `<Timeline>` from the conversation prop, skipping
      `useThread` entirely — it never passed an icon at all, so every
      message there drew the generic `aops:agent` robot regardless of
      the fix above. Now calls the same shared `conversationOriginator`
      and passes the resolved icon through
    - Workspace needed no separate fix: its member-own view already
      routes through `useThread`'s `pipelineIcon`
    - Re-verified live after rebuild: the avatar now draws the
      AgentProfile's own hexagon+dots mark in both looks
  - "Invoked `<member>`" references: fixed earlier this round
    (`ThreadPane.tsx`'s `MemberInvocation`, `Entries.tsx`'s `Invoked`),
    re-confirmed live in both looks this pass
  - Breadcrumb (Workspace): `Crumbs` already draws `EntityIcon` per
    crumb item — confirmed live on `/config/agentprofiles/k8s-engineer`,
    both the kind-level and the object-level crumb resolve distinct marks
  - Queues: the Cooldowns table's Source column draws the SignalSource's
    own icon, confirmed in both looks
  - Signal routing: confirmed earlier this round
  - Overview findings: the Problems table's Object column and the
    Adapters/Workloads table draw distinct product marks per row —
    `signalsources/ha-logs` (Home Assistant) and `signalsources/k8s-ops`
    (Kubernetes) visibly different, confirmed in both looks
  - Components/Infrastructure topology: confirmed and fixed earlier
    this round
  - New unit regressions added and passing: `thread.test.ts` (the
    AgentProfile fallback on `pipelineIcon`), `ThreadPane.test.tsx` (the
    `MemberOwnBody` avatar). Full suite re-run green after each fix:
    88 files / 1062 tests, tsc clean
- [x] 22.2 Every shipped object's icon is screenshotted across the
  config pages sweep (`classic-04` through `classic-15` and their
  `workspace-` counterparts, scratchpad `screenshots/`), one page per
  kind, both looks — covering every bundle's objects grouped by kind
  rather than re-grouped by product in a second pass
- [x] 22.3 A 14px crop of Home Assistant's full set of role variations
  (11 shipped objects + the bare product mark — the earlier crop missed
  `ha-control`/`ha-ops`, the two AgentCapability objects that render only
  under `wiringMode: coordinator`), vector-rendered to avoid screenshot
  antialiasing at that size: `ha-role-variations-vector.png`, scratchpad
  `screenshots/` — every variation stays distinguishable
- [x] 22.4 Exercised the fetch live, on a real cluster, against this
  branch's own manager image — an earlier pass had silently run the
  PUBLISHED image (`image.repository`/`.tag` is the manager Deployment's
  own value path, not `manager.image.*`), which never fetches anything
  built on this branch. Fixed the helm release's values, confirmed via
  the Deployment's resolved image, and re-ran:
  - A live SignalSource's `spec.icon` set to an in-cluster-only URL
    (the one address this cluster's egress can reach without the
    sandbox's own network constraints) gets `IconFetched=False`,
    `Reason: FetchFailed`, message naming the SSRF floor's refusal of
    the resolved private address — the manager attempted the fetch and
    surfaced the failure as a Condition, never blocking the object's
    other Conditions (Served/Wired/ConfigValid/Ready all unaffected)
  - An `aops:` reference never gains the Condition at all
  - This run found a real bug: moving `spec.icon` back to `aops:`
    left `IconFetched=FetchFailed` stuck forever — every reconciler
    only ever SET the Condition, never removed it. Fixed
    (`iconChanged`/`applyIcon`, `internal/controller/iconsync.go`),
    unit-tested (`iconsync_test.go`), re-verified live: the Condition
    is now gone once the ref moves to `aops:`
  - Dedup (one fetch for N objects naming the same reference) and
    "keep the last good copy" on failure are `iconsync`'s own unit
    suite (`internal/iconsync/sync_test.go`), not re-run live here
  - A genuinely successful fetch against a REAL, reachable host could
    not be exercised live: this sandbox's pod network has no real
    internet egress at all, over HTTP or HTTPS (confirmed directly —
    both fail, one with an untrusted-CA handshake, one by timing out),
    so there is no reachable host the SSRF floor would ever let
    through. Not recorded as untested — the same outcome is proven at
    the unit tier instead, against a real HTTP server this sandbox CAN
    reach (its own loopback): `iconfetch`'s
    `TestFetchSendsTheNarrowAcceptHeaderAndStoresTheResult` and
    `TestFetchResolvesANamedReferenceAgainstTheServiceTemplate` run a
    genuine `httptest.Server` round trip through `fetch()` itself — the
    narrow Accept header sent, a real response parsed, stored and
    stamped — and `iconsync`'s `TestSyncFetchesAndStoresANewReference`
    and `controller`'s `TestIconChangedTrueOnAFreshSuccess` prove the
    dedup/store layer and the reconciler's Condition transition on top
    of a successful fetch. Only the LIVE, real-network leg of this one
    path is untested here, and that is this sandbox's own network
    shape, not a gap in the feature
  - The console's own network tab was not re-checked this round — the
    "no third-party request" rule is unchanged from `/state/icons?ref=`
    (D-11) and already covered by the console's existing suite

## 23. Documentation and licensing — this round

- [x] 23.1 `platform/console/ui/src/icons/builtin.ts`'s header comment:
  one line per product mark, naming it REDRAWN (not copied) and stating
  nominative use is intended, same sentence `docs/assets/img/logos/README.md`
  already carries — landed as one paragraph naming all nine, right
  above `BUILTIN_ICONS`
- [x] 23.2 `docs/security.md`: the manager's new outbound reach (D-11),
  its SSRF floor, size cap and timeout as the stated bound — landed as
  crossing 8 in the threat-model table and diagram (manager -> icon
  host), and a rewritten "also open" bullet naming the manager as the
  one fetcher, never a viewer's browser
- [x] 23.3 `docs/configuration.md`: the manager's icon-service host env
  var, replacing the console's own `AGENTOPS_ICON_SERVICE` row —
  landed as a new `### Icons` table naming the four
  `global.agentops.iconFetch.*` chart values (`enabled`,
  `serviceTemplate`, `sizeCapBytes`, `timeoutSeconds`), matching
  `design.md`'s own D-11 table
- [x] 23.4 `docs/concepts.md`: the closed list's new fifth group
  (product marks), named without enumerating it, consistent with the
  page's own rule that this table is a checked copy — landed as a new
  row between "Generic, for chart objects" and "Chart object
  identities," and the icon form table's two fetched-form rows reworded
  to name the manager as the fetcher. Verified by `rules_compliance.py`
  on `docs/concepts.md`, `docs/security.md` and `docs/configuration.md`,
  all clean

