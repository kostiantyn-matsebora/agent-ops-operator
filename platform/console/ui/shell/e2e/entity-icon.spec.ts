import { expect, test } from './support/coverage'
import { testid } from '@agentops/console-sdk/model/testids'
import { BUILTIN_ICONS } from '@agentops/console-sdk/icons/builtin'
import { startHarness, type Harness } from './support/mock'

// console-entity-icons, scenario "A fetched icon fails to load" (under "One
// resolution serves every surface"), and "An air-gapped install" (under "No
// browser ever reaches a third party for an icon") — in a real browser,
// where only the browser (never jsdom) actually fires an `onError` or
// issues a request.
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
  await expect(page.getByTestId(testid.entityIcon('pending-1')).locator('svg path')).toHaveAttribute('d', BUILTIN_ICONS.pipeline)
  await expect(page.getByTestId(testid.entityIcon('working-1')).locator('svg path')).toHaveAttribute('d', BUILTIN_ICONS.kubernetes)
})

test('a declared icon that fails to load falls back to the kind default', async ({ page }) => {
  h = await startHarness({ icons: { 'pipelines/alert-triage': 'http://127.0.0.1:1/missing-icon.png' } })
  await page.goto(`${h.url}/conversations`)
  const row = page.getByTestId(testid.row('pending-1'))
  await expect(row).toBeVisible({ timeout: 15_000 })
  // The <img> is present first (the declared reference resolves to an image
  // before the browser reports it cannot load), then swaps to the built-in
  // path once the real `onerror` event fires — jsdom never fires this.
  await expect(page.getByTestId(testid.entityIcon('pending-1')).locator('svg path')).toHaveAttribute('d', BUILTIN_ICONS.pipeline, { timeout: 15_000 })
})

// entity-icons design D-11: the browser never fetches a third party for a
// <set>:<name> reference — only the console's own /api/icons proxy, which
// this harness 404s (standing in for a manager that has not fetched it),
// falling back to the kind default the same way an unreachable image does.
test('a <set>:<name> reference resolves through the console origin and reaches no other origin', async ({ page }) => {
  h = await startHarness({ icons: { 'pipelines/alert-triage': 'mdi:kubernetes' } })
  const requested: string[] = []
  page.on('request', (r) => requested.push(r.url()))
  await page.goto(`${h.url}/conversations`)
  const row = page.getByTestId(testid.row('pending-1'))
  await expect(row).toBeVisible({ timeout: 15_000 })
  await expect(page.getByTestId(testid.entityIcon('pending-1')).locator('svg path')).toHaveAttribute('d', BUILTIN_ICONS.pipeline, { timeout: 15_000 })
  const foreign = requested.filter((u) => !u.startsWith(h.url) && !u.startsWith('data:'))
  expect(foreign).toEqual([])
  expect(requested.some((u) => u.startsWith(h.url + '/api/icons?ref='))).toBe(true)
})
