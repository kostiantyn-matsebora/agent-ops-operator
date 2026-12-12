import { expect, test } from './support/coverage'
import { testid } from '../src/model/testids'
import { BUILTIN_ICONS } from '../src/icons/builtin'
import { startHarness, type Harness } from './support/mock'

// console-entity-icons, scenario "A fetched icon fails to load", and "The
// built-in set works with no network" — in a real browser, where only the
// browser (never jsdom) actually fires an `onError` or issues a request.
//
// The conversation list is the surface: every row already carries its
// pipeline's icon end to end (ConversationRow → EntityIcon →
// useEntityIcon()'s vocabulary lookup), so this needs no new wiring.

let h: Harness
test.afterEach(async () => {
  await h.stop()
})

test('a row draws its pipeline\'s declared icon, and another with none draws the kind default', async ({ page }) => {
  h = await startHarness({ icons: { 'pipelines/k8s-observe': 'aops:kubernetes' } })
  await page.goto(`${h.url}/conversations`)
  const declared = page.getByTestId(testid.row('working-1')) // pipeline: k8s-observe, declared above
  const defaulted = page.getByTestId(testid.row('pending-1')) // pipeline: alert-triage, nothing declared
  await expect(declared).toBeVisible({ timeout: 15_000 })
  await expect(defaulted.locator('.wk-av svg path')).toHaveAttribute('d', BUILTIN_ICONS.pipeline)
  await expect(declared.locator('.wk-av svg path')).toHaveAttribute('d', BUILTIN_ICONS.kubernetes)
})

test('a declared icon that fails to load falls back to the kind default', async ({ page }) => {
  h = await startHarness({ icons: { 'pipelines/alert-triage': 'http://127.0.0.1:1/missing-icon.png' } })
  await page.goto(`${h.url}/conversations`)
  const row = page.getByTestId(testid.row('pending-1'))
  await expect(row).toBeVisible({ timeout: 15_000 })
  // The <img> is present first (the declared reference resolves to an image
  // before the browser reports it cannot load), then swaps to the built-in
  // path once the real `onerror` event fires — jsdom never fires this.
  await expect(row.locator('.wk-av svg path')).toHaveAttribute('d', BUILTIN_ICONS.pipeline, { timeout: 15_000 })
})

test('with the icon service disabled, a <set>:<name> reference draws the kind default and reaches no other origin', async ({ page }) => {
  await page.addInitScript(() => {
    // Same global `model/icon.ts` reads — set before any page script runs.
    ;(window as unknown as { AGENTOPS_ICON_SERVICE: string }).AGENTOPS_ICON_SERVICE = ''
  })
  h = await startHarness({ icons: { 'pipelines/alert-triage': 'mdi:kubernetes' } })
  const requested: string[] = []
  page.on('request', (r) => requested.push(r.url()))
  await page.goto(`${h.url}/conversations`)
  const row = page.getByTestId(testid.row('pending-1'))
  await expect(row).toBeVisible({ timeout: 15_000 })
  await expect(row.locator('.wk-av svg path')).toHaveAttribute('d', BUILTIN_ICONS.pipeline)
  const foreign = requested.filter((u) => !u.startsWith(h.url) && !u.startsWith('data:'))
  expect(foreign).toEqual([])
})
