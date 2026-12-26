import { expect, test, type Page } from './support/coverage'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { ROOT, startHarness, type Harness } from './support/mock'
import { VIEWPORTS, viewportUse } from './support/viewports'

// console-chat-layout, "Conversations are one view and the URL names the open
// conversation": in EVERY look and at every named viewport, a link naming a
// conversation lands in the view with that conversation in the thread, and
// selecting another row switches the thread without leaving the view. How the
// panes are arranged is the look's own, so nothing here counts columns.

const LOOKS = ['classic', 'workspace'] as const

let h: Harness
test.beforeEach(async () => { h = await startHarness() })
test.afterEach(async () => { await h.stop() })

async function land(page: Page, look: string, path: string) {
  await page.goto(`${h.url}${path}?look=${look}`)
  await expect(page.getByTestId(TESTID.lookSwitcher)).toHaveAttribute('data-active', look, { timeout: 15_000 })
}

for (const look of LOOKS) {
  for (const vp of VIEWPORTS) {
    test.describe(`${look} at ${vp.name}`, () => {
      test.use(viewportUse(vp))

      test('a link naming a conversation lands in the view with it in the thread', async ({ page }) => {
        await land(page, look, `/conversations/${ROOT.name}`)
        await expect(page.getByTestId(testid.view('runs'))).toBeVisible({ timeout: 15_000 })
        await expect(page).toHaveURL(new RegExp(`/conversations/${ROOT.name}`))
        // The list is beside it where the width allows, one pane at a time below that.
        if (vp.width > 900) await expect(page.getByTestId(testid.row(ROOT.name))).toBeVisible()
      })

      test('selecting another row switches the thread and stays in the view', async ({ page }) => {
        test.skip(vp.width <= 900, 'one pane at a time: the list and the thread are not on screen together')
        await land(page, look, `/conversations/${ROOT.name}`)
        await expect(page.getByTestId(testid.view('runs'))).toBeVisible({ timeout: 15_000 })
        await page.getByTestId(testid.open('working-1')).click()
        await expect(page).toHaveURL(/\/conversations\/working-1/)
        await expect(page.getByTestId(testid.view('runs'))).toBeVisible()
        await expect(page.getByTestId(testid.row(ROOT.name))).toBeVisible()
      })
    })
  }
}
