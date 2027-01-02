import { expect, test, type Page } from './support/coverage'
import { startHarness, type Harness } from './support/mock'

// The live trace (runtime-trace) in a real browser, driven by a real SSE
// connection — not jsdom. `Trace.test.tsx` and `trace.test.ts` already pin
// what one batch of events MEANS; this file is the one thing those suites
// cannot prove: that a `trace` event the mock writes to an open stream
// connection, one at a time, actually reaches `stream.ts`'s subscription,
// survives its batching window, and renders through `buildTraceEntries` into
// the DOM in arrival order — including the gap a dropped sequence number
// leaves — and that the level/hide-thinking controls persist to a REAL
// `localStorage` across a REAL reload (see `stream-chip.spec.ts`'s own
// comment for why `page.route` cannot stand in for an SSE connection's
// lifetime).

const CONVERSATION = 'working-1' // the mock's own "Working" fixture row (presence: true, inflight.runId: 'run-w')
const RUN = 'run-w'

let h: Harness
test.beforeEach(async () => {
  h = await startHarness()
})
test.afterEach(async () => {
  await h.stop()
})

async function open(page: Page) {
  await page.goto(`${h.url}/conversations/${CONVERSATION}?look=workspace`)
  await expect(page.locator('html')).toHaveAttribute('data-look', 'workspace', { timeout: 15_000 })
  // The header's trace controls are drawn as soon as the thread loads,
  // whether or not any trace event has arrived yet — a stable anchor that the
  // page is ready to receive the stream.
  await expect(page.getByTestId('trace-level')).toBeVisible({ timeout: 15_000 })
}

function trace(over: Record<string, unknown>) {
  h.push('trace', { convo: CONVERSATION, runId: RUN, ...over })
}

const stream = (page: Page) => page.getByTestId('trace-stream')
const kindsOf = (page: Page) =>
  stream(page).evaluate((el) => [...el.children].map((c) => c.getAttribute('data-testid')))

test.describe('the live trace stream', () => {
  test('draws thinking, a tool call, text and a gap, in arrival order, as each event lands', async ({ page }) => {
    await open(page)

    // 1. thinking
    trace({ seq: 1, kind: 'thinking', text: 'Checking the rollout status for checkout-api' })
    const thinking = page.getByTestId('trace-thinking')
    await expect(thinking).toBeVisible()
    await expect(thinking).toContainText('Checking the rollout status for checkout-api')

    // 2. a tool call that starts, updates and ends — successfully
    trace({ seq: 2, kind: 'tool.start', toolCallId: 'call-1', tool: 'kubectl_get', arguments: 'pods -n storefront' })
    const toolOk = page.locator('[data-testid="trace-tool"][data-tool="kubectl_get"]')
    await expect(toolOk).toBeVisible()
    await expect(toolOk).toHaveAttribute('data-state', 'running')
    await expect(toolOk).toContainText('running…')

    trace({ seq: 3, kind: 'tool.update', toolCallId: 'call-1', output: 'pod/checkout-api-6f9 Running' })
    await expect(toolOk).toContainText('pod/checkout-api-6f9 Running')
    await expect(toolOk).toHaveAttribute('data-state', 'running')

    trace({ seq: 4, kind: 'tool.end', toolCallId: 'call-1', success: true, output: 'rollout healthy' })
    await expect(toolOk).toHaveAttribute('data-state', 'ok')
    await expect(toolOk).toContainText('done')

    // 3. text
    trace({ seq: 5, kind: 'text', text: 'Rollout looks healthy.' })
    const text = page.getByTestId('trace-text')
    await expect(text).toBeVisible()
    await expect(text).toContainText('Rollout looks healthy.')

    // 4. a deliberate seq jump (6 and 7 never arrive) — a visible, un-repaired gap
    trace({ seq: 8, kind: 'tool.start', toolCallId: 'call-2', tool: 'kubectl_rollout_undo', arguments: 'deploy/checkout-api' })
    const toolFailed = page.locator('[data-testid="trace-tool"][data-tool="kubectl_rollout_undo"]')
    await expect(page.getByTestId('trace-gap')).toBeVisible()
    await expect(toolFailed).toHaveAttribute('data-state', 'running')

    // 5. the second tool call ends in FAILURE — distinct styling from the first
    trace({ seq: 9, kind: 'tool.end', toolCallId: 'call-2', success: false, output: 'error: deployment not found' })
    await expect(toolFailed).toHaveAttribute('data-state', 'error')
    await expect(toolFailed).toContainText('failed')
    await expect(toolOk).toHaveAttribute('data-state', 'ok') // unaffected by the second call

    // The whole run, in the order the events actually arrived — the one fact
    // no per-entry assertion above proves on its own.
    await expect.poll(() => kindsOf(page)).toEqual([
      'trace-thinking', 'trace-tool', 'trace-text', 'trace-gap', 'trace-tool',
    ])
  })

  test('the level switch filters live, and hide-thinking collapses the thinking block, in the real DOM', async ({ page }) => {
    await open(page)
    trace({ seq: 1, kind: 'thinking', text: 'a whole chain of reasoning' })
    trace({ seq: 2, kind: 'tool.start', toolCallId: 'call-1', tool: 'kubectl_get', arguments: 'pods' })
    trace({ seq: 3, kind: 'text', text: 'Rollout looks healthy.' })
    await expect(page.getByTestId('trace-thinking')).toBeVisible()
    await expect(page.getByTestId('trace-text')).toBeVisible()
    await expect(page.locator('[data-testid="trace-tool"]')).toBeVisible()

    const levels = page.getByTestId('trace-level')
    await levels.getByRole('button', { name: 'Tools' }).click()
    await expect(levels.getByRole('button', { name: 'Tools' })).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByTestId('trace-thinking')).toBeHidden()
    await expect(page.getByTestId('trace-text')).toBeHidden()
    await expect(page.locator('[data-testid="trace-tool"]')).toBeVisible()

    await levels.getByRole('button', { name: 'Off' }).click()
    await expect(stream(page)).toHaveCount(0)

    await levels.getByRole('button', { name: 'Full' }).click()
    await expect(page.getByTestId('trace-thinking')).toBeVisible()
    await expect(page.getByTestId('trace-text')).toBeVisible()

    const hide = page.getByTestId('trace-hide-thinking')
    await hide.click()
    await expect(hide).toHaveAttribute('aria-pressed', 'true')
    const thinking = page.getByTestId('trace-thinking')
    await expect(thinking).toHaveClass(/hid/)
    await expect(thinking).not.toContainText('a whole chain of reasoning')
    // The tool and text blocks are untouched by hide-thinking.
    await expect(page.getByTestId('trace-text')).toContainText('Rollout looks healthy.')
  })

  test('the level and hide-thinking choices survive a real reload, through real localStorage', async ({ page }) => {
    await open(page)
    await page.getByTestId('trace-level').getByRole('button', { name: 'Tools' }).click()
    await page.getByTestId('trace-hide-thinking').click()
    await expect(page.getByTestId('trace-hide-thinking')).toHaveAttribute('aria-pressed', 'true')

    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('data-look', 'workspace', { timeout: 15_000 })
    await expect(page.getByTestId('trace-level')).toBeVisible({ timeout: 15_000 })

    // Not a snapshot of the component held across the reload — a fresh mount
    // re-reading the same two real localStorage keys the first mount wrote.
    await expect(page.getByTestId('trace-level').getByRole('button', { name: 'Tools' })).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByTestId('trace-level').getByRole('button', { name: 'Full' })).toHaveAttribute('aria-pressed', 'false')
    await expect(page.getByTestId('trace-hide-thinking')).toHaveAttribute('aria-pressed', 'true')

    const stored = await page.evaluate(() => ({ level: localStorage.getItem('rt.level'), hide: localStorage.getItem('rt.hide') }))
    expect(stored).toEqual({ level: 'tools', hide: '1' })
  })
})
