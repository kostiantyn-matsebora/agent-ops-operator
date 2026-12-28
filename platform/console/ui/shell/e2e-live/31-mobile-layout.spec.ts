import { expect, test } from './support/test'
import { TESTID } from '@agentops/console-sdk/model/testids'

// Item #31 QA — at a real phone width, the Inbox panel used to render as a
// fixed-width column beside the list regardless of how little room was
// left, overflowing the viewport and leaving the Inbox's own text bleeding
// behind the list. Separately, the app-level PatternFly nav sidebar forced
// itself back open on every resize, staying `pf-m-expanded` over the
// content and intercepting clicks meant for what was underneath. Both are
// measured live at 375px, the viewport this spec runs at.

test.use({ viewport: { width: 375, height: 812 } })

test('#31 the Inbox fills the screen, never a squeezed column, below the mobile breakpoint', async ({ page }) => {
  await page.goto('/conversations')
  // The app-level nav must start CLOSED here — `aria-hidden`, not merely
  // visually tucked away — or it sits on top of everything that follows.
  await expect(page.getByTestId(TESTID.appNav)).toHaveAttribute('aria-hidden', 'true')

  // At phone width the conversation list IS the screen: the Inbox fills it,
  // there is no separate "filters" drawer to open.
  const inbox = page.getByTestId(TESTID.inbox)
  await expect(inbox).toBeVisible()
  await expect(page.getByTestId(TESTID.chatView)).toHaveAttribute('data-view', 'list')
  const box = (await inbox.boundingBox())!
  expect(box.x, 'the Inbox must start inside the viewport').toBeGreaterThanOrEqual(0)
  expect(box.x + box.width, 'the Inbox must not be a column wider than the phone').toBeLessThanOrEqual(375)

  const bodyScrollWidth = await page.evaluate(() => document.body.scrollWidth)
  expect(bodyScrollWidth, 'the page must not need horizontal scrolling at a phone width').toBeLessThanOrEqual(400)

  // Picking a scope from the Inbox's own scope group keeps the list on screen.
  const scopes = inbox.getByRole('group', { name: 'Conversation scopes' })
  await scopes.getByRole('button', { name: 'Working' }).click()
  await expect(scopes.getByRole('button', { name: 'Working' })).toHaveAttribute('aria-pressed', 'true')
  await expect(inbox).toBeVisible()
  await page.screenshot({ path: 'e2e-live/proofs/31-mobile-inbox-drawer.png', fullPage: true })
})

test('#31 the app nav opens as a drawer on request, via the masthead toggle', async ({ page }) => {
  await page.goto('/conversations')
  await expect(page.getByTestId(TESTID.appNav)).toHaveAttribute('aria-hidden', 'true')
  await expect(page.getByRole('link', { name: /^Overview/ })).toHaveCount(0)

  await page.getByRole('button', { name: 'Toggle navigation' }).click()
  await expect(page.getByRole('link', { name: /^Overview/ })).toBeVisible()
  await page.screenshot({ path: 'e2e-live/proofs/31-mobile-app-nav-drawer.png', fullPage: true })
})
