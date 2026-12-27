import { expect, test } from './support/test'
import { testid } from '@agentops/console-sdk/model/testids'
import { BUILTIN_ICONS } from '@agentops/console-sdk/icons/builtin'
import { loadFixtures } from './support/fixtures'
import { kubectl } from './support/kube'

// entity-icons, section 11 — proof against a REAL chart install and a real
// browser, not the mocked suite.
//
// 11.1: a chart-shipped object that D-8 gives a non-default icon shows it —
// the kubernetes bundle's `cluster-events` SignalSource (aops:kubernetes) and
// the prometheus bundle's `alerts` SignalSource (aops:alert), both rendered
// by `kubernetes.enabled`/`prometheus.alertmanager.enabled` regardless of
// wiring. And a conversation shows its ORIGINATING PIPELINE's icon, never the
// Conversation kind's own default — `e2e-console` (the pack's own Pipeline,
// SetupWiring in wiring.go) declares no icon of its own, so this is also the
// live proof of the entityIcon.ts fallback-target fix: a wrong fallback would
// show `aops:conversation` here, not `aops:pipeline`.
//
// 11.2: a live `kubectl patch` of a Channel's `spec.icon`, read back on an
// ALREADY-OPEN detail page with no reload — the SSE-applied delta
// (api/apply.ts writing `ev.detail` into the `['detail', kind, name]` query
// cache), never a poll.

const f = loadFixtures()

// Both looks render the detail page's object icon as an SVG `<path>` inside
// its own, single `<h1>` — `workspace/pages/config/ConfigDetail.tsx`'s
// `.wk-cfg-title`, the removed classic look's PatternFly `<Title
// headingLevel="h1">`. Neither carries a shared class, so `h1 svg path` is
// the one selector that reads correctly in both — `.first()` because a
// PatternFly status `Label` (the health chip, further right in the same
// heading) can carry its own status icon, and the entity icon is always the
// FIRST element the heading renders.
function titleIconPath(page: import('@playwright/test').Page) {
  return page.locator('h1').first().locator('svg path').first()
}

// The kubernetes bundle declares `aops:cluster-events` on its SignalSource.
test('a chart-shipped SignalSource shows its bundle icon, never the kind default', async ({ page }) => {
  await page.goto('/config/signalsources/cluster-events')
  await expect(page.locator('h1')).toBeVisible({ timeout: 20_000 })
  await expect(titleIconPath(page)).toHaveAttribute('d', BUILTIN_ICONS['cluster-events'])
})

// The prometheus bundle declares `aops:alert-source` on its `alerts` SignalSource
// (rendered only where `prometheus.alertmanager.enabled`).
// INSTALL GAP: the e2e install does not enable the prometheus bundle, so no
// `alerts` SignalSource exists. The cluster-events test above covers the same
// bundle-icon path on a source the install does ship.
test.skip("the prometheus bundle's alerts SignalSource shows its bundle icon, never the kind default", async ({ page }) => {
  await page.goto('/config/signalsources/alerts')
  await expect(page.locator('h1')).toBeVisible({ timeout: 20_000 })
  await expect(titleIconPath(page)).toHaveAttribute('d', BUILTIN_ICONS['alert-source'])
})

test("a conversation shows its originating Pipeline's icon, not the Conversation kind's own default", async ({ page, look }) => {
  const name = f.conversations.prefixTask.name
  await page.goto('/conversations')
  const row = page.getByTestId(testid.row(name))
  await expect(row).toBeVisible({ timeout: 20_000 })
  // workspace's row also carries an inline "Actions for…" kebab icon, so its
  // avatar needs the stable `rowIcon` identifier to disambiguate. Classic's
  // row carries a SECOND EntityIcon of its own (the plain-pipeline badge,
  // `RowBadges`) beside the avatar — same kind, same name, so same resolved
  // icon here, but `.first()` keeps this a single-element locator either way,
  // which Playwright's own `toHaveAttribute` requires.
  const avatarPath =
    look === 'workspace'
      ? row.getByTestId(testid.entityIcon(name)).locator('svg path').first()
      : row.locator('svg path').first()
  // `e2e-console` (SetupWiring, wiring.go) declares no icon of its own, so
  // the floor is the PIPELINE kind's default — never `aops:conversation`,
  // which is what the fix in model/entityIcon.ts corrects for real here.
  await expect(avatarPath).toHaveAttribute('d', BUILTIN_ICONS.pipeline)
})

// Section 13 (PR #596 review): a kind table's REFERENCE columns (profile,
// capability, runtime, coordinator, source, and the chip columns sources/
// channels/escalatesTo/toolsets/mcpConfigs) drew plain text, found on a real
// install's `/config/signals` page — the `source` cell showed no icon at
// all. Fixed in `model/config.ts` (`REFERENCE_COLUMN_KIND`/`CHIP_COLUMN_KIND`/
// `adapterColumnKind`) and both looks' `ColumnValue`.
test("a kind table's reference columns draw the resolved icon, not plain text", async ({ page }) => {
  await page.goto('/config/signals')
  await expect(page.locator('table')).toBeVisible({ timeout: 20_000 })
  // A Signal's `source` cell names the SignalSource that received it.
  const row = page.locator('tr', { hasText: 'e2e-tasks' }).first()
  await expect(row).toBeVisible()
  await expect(row.locator('svg path').first()).toBeVisible()

  await page.goto('/config/pipelines')
  const pipelineRow = page.locator('tr', { hasText: f.conversations.prefixTask.pipeline }).first()
  await expect(pipelineRow).toBeVisible()
  // profile, sources, channels, toolsets and mcpConfigs each resolve now —
  // several distinct icon paths in the same row, not one shared glyph.
  const distinctPaths = await pipelineRow.locator('svg path').evaluateAll((els) => new Set(els.map((e) => e.getAttribute('d'))).size)
  expect(distinctPaths).toBeGreaterThan(1)
})

// Same review: a Pipeline/Coordinator detail's "Resolved capabilities" card
// named its AgentRuntime by name only — `<Plain>{r.runtime}</Plain>` — never
// drawing the runtime's own icon, unlike every other reference on the page.
test("a detail's Resolved capabilities card draws the Runtime's own icon", async ({ page }) => {
  await page.goto(`/config/pipelines/${f.conversations.prefixTask.pipeline}`)
  // `ancestor-or-self::dt[1]`, not a fixed number of `..` steps: workspace's
  // `<dt>Runtime</dt>` IS the matched element (its own parent is the `<dl>`),
  // but classic's PatternFly `DescriptionListTerm` wraps the text in its own
  // inner `<span class="pf-v6-c-description-list__text">`, which
  // `getByText(exact: true)` resolves to instead of the `<dt>` (that span's
  // parent IS the `<dt>`). One fixed `../following-sibling` either finds the
  // `<dl>`'s sibling (wrong, in workspace) or the `<dt>`'s sibling (wrong, in
  // classic) — walking up to the nearest `dt` ancestor-or-self first lands on
  // the same element in both looks, so its following sibling is always the
  // `<dd>`.
  const runtimeRow = page.getByText('Runtime', { exact: true }).locator('xpath=ancestor-or-self::dt[1]/following-sibling::*[1]')
  await expect(runtimeRow.locator('svg path').first()).toBeVisible({ timeout: 20_000 })
})

test('a live-patched Channel icon appears on an already-open page with no reload', async ({ page }) => {
  await page.goto('/config/channels/console')
  await expect(page.locator('h1')).toBeVisible({ timeout: 20_000 })
  // The chart's own icon for the console channel.
  await expect(titleIconPath(page)).toHaveAttribute('d', BUILTIN_ICONS['console-channel'])

  try {
    kubectl(['patch', 'channel.agentops.dev', 'console', '--type=merge', '-p', '{"spec":{"icon":"aops:schedule"}}'])
    // No page.reload() anywhere in this test — the point is the live SSE
    // delta, not a re-fetch.
    await expect(titleIconPath(page)).toHaveAttribute('d', BUILTIN_ICONS.schedule, { timeout: 20_000 })
  } finally {
    kubectl(['patch', 'channel.agentops.dev', 'console', '--type=merge', '-p', '{"spec":{"icon":"aops:console-channel"}}'])
    await expect(titleIconPath(page)).toHaveAttribute('d', BUILTIN_ICONS['console-channel'], { timeout: 20_000 })
  }
})
