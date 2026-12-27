import { expect, test } from './support/test'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { loadFixtures } from './support/fixtures'

// Table item #16 — the Runs view keeps a run's raw result text UNCHANGED,
// shows turns/tool-calls tables for a run that reported them (the stub
// runtime's `calls` directive, test/stubruntime/main.go — real runtime
// contract, not a hand-crafted /work/done payload), and shows NEITHER table
// for a run that reported neither.

const f = loadFixtures()

test('#16 Runs view: raw text unchanged, turns/tool-calls tables only where the run actually reported them', async ({ page }) => {
  await page.goto(`/conversations/${f.conversations.runsTask}`)
  await expect(page.getByTestId(TESTID.timeline)).toBeVisible({ timeout: 20_000 })
  await page.getByTestId(testid.view('runs')).click()

  // Scoped to the Runs panel, never the bare page: the sidebar's own row for
  // this same conversation shows the identical result text as its snippet,
  // so an unscoped getByText matches both and fails strict mode.
  // Each run is its own `runs-view` card; the panel holding them is the timeline body.
  await expect(page.getByTestId(TESTID.runsView)).toHaveCount(2)
  const runsView = page.getByRole('tabpanel')
  await expect(runsView).toBeVisible()

  // Run 1 (`calls`): raw result text verbatim, plus both tables with real values.
  await expect(runsView.getByText('[stub] made two model calls and one tool call', { exact: true })).toBeVisible()
  // PatternFly's <Table> renders role="grid", not the implicit HTML "table"
  // role — matched on the `aria-label` attribute directly instead.
  const turnsTable = runsView.getByRole('table', { name: 'Turns', exact: true })
  await expect(turnsTable).toBeVisible()
  await expect(turnsTable.getByText('stub-model').first()).toBeVisible()
  await expect(turnsTable.getByText('tool_use')).toBeVisible()
  await expect(turnsTable.getByText('end_turn')).toBeVisible()
  const toolCallsTable = runsView.getByRole('table', { name: 'Tool calls', exact: true })
  await expect(toolCallsTable).toBeVisible()
  await expect(toolCallsTable.getByText('lookup', { exact: true })).toBeVisible()
  await expect(toolCallsTable.getByText('stub', { exact: true })).toBeVisible()

  // Run 2 (plain echo): raw result text verbatim, and NEITHER table renders
  // for it — `Turns – N model calls` / `Tool calls – N` only ever appear
  // for run 1's own section above, never duplicated for run 2.
  await expect(runsView.getByText(`[stub] plainrun-${f.stamp}`, { exact: true })).toBeVisible()
  await expect(runsView.getByText(/^Turns –/)).toHaveCount(1)
  await expect(runsView.getByText(/^Tool calls –/)).toHaveCount(1)
  await page.screenshot({ path: 'e2e-live/proofs/16-runs-view-turns-tool-calls.png', fullPage: true })
})
