import { expect, test } from './support/test'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { loadFixtures } from './support/fixtures'

// Item #24 — originally pinned a hover tooltip on the "All" badge explaining a
// gap between its number and the visible rows. The workspace look redefined the
// badge: it counts UNREAD CONVERSATIONS (the nav footnote says so), and it
// carries no tooltip. This spec now pins that meaning: the badge is a number,
// it moves by one when one conversation goes read -> unread, and hovering it
// raises no tooltip.

const f = loadFixtures()

test('#24 the scope badge counts unread conversations and carries no tooltip', async ({ page }) => {
  const name = f.conversations.markTask
  await page.goto('/conversations')
  await expect(page.getByTestId(TESTID.inbox)).toBeVisible()
  const scope = page.getByTestId(testid.scope('Open'))
  const badge = scope.getByText(/^\d+$/)
  await expect(badge).toBeVisible()

  await badge.hover()
  await expect(page.getByRole('tooltip')).toHaveCount(0)

  await expect(page.getByTestId(testid.row(name))).toBeVisible({ timeout: 20_000 })
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  const bar = page.getByTestId(TESTID.selectionBar)

  await page.getByTestId(testid.select(name)).check()
  await bar.getByTestId(TESTID.markRead).click()
  await expect(page.getByTestId(testid.unread(name))).toHaveCount(0)
  const read = Number(await badge.innerText())

  // onDone ends selection mode, so re-enter it before each further selection.
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await page.getByTestId(testid.select(name)).check()
  await bar.getByTestId(TESTID.markUnread).click()
  await expect(page.getByTestId(testid.unread(name))).toBeVisible({ timeout: 10_000 })
  await expect(badge).toHaveText(String(read + 1))

  // Leave the shared fixture read, as the other specs expect.
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await page.getByTestId(testid.select(name)).check()
  await bar.getByTestId(TESTID.markRead).click()
  await expect(badge).toHaveText(String(read))

  await page.screenshot({ path: 'e2e-live/proofs/24-all-badge-unread-count.png', fullPage: true })
})
