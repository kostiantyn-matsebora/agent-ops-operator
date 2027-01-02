import { test, type Page } from '@playwright/test'
import { createServer, type Server, type ServerResponse } from 'node:http'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { extname, join, normalize } from 'node:path'
import type { AddressInfo } from 'node:net'
import { NOW, TRACE_CONVERSATION, TRACE_RUN, answer, traceEvents } from './fixture'

// The site's console screenshots, produced rather than captured.
//
// It drives the SAME bundle the image embeds — served from `dist/` over a local
// http server, exactly as e2e/stream-chip.spec.ts does — against the curated
// fixture next door, and writes both theme variants of each view into the
// site's asset directory.
//
// Run it deliberately, never as part of `npm test`:
//
//   npx playwright install chromium && npm run screenshots
//
// THE OUTPUT MUST BE BYTE-STABLE between runs, or every future diff is
// unreadable. Three things buy that, and all three are load-bearing:
//
//   - the clock is PINNED, so every "3m ago" is the same string;
//   - animations are disabled AND SMIL is paused, because the topology graph
//     animates its edges in SVG, which the Playwright option does not cover;
//   - the viewport is fixed and the capture is of the viewport, not the page,
//     so a row more or less never changes the image's shape.

// ONE fixed WIDTH and ONE fixed height. The workspace look never scrolls the
// page — its panes scroll inside themselves — so there is no content height to
// fit, and every view is the window a viewer sees. At 1920 no table column is
// squeezed, so every screenshot is the same product at the same size.
const WIDTH = 1920
const WORKSPACE_HEIGHT = 1000

// FOUR LEVELS UP: the working directory is platform/console/ui/shell/ (an npm workspace runs a script in its own package directory).
//
// It was `../..` when the console was at console/ui, and the restructure that
// gave every component a directory named for its image added the `platform/`
// level without moving this. The run then wrote to platform/docs/assets/ — a
// junk directory beside the module — and REPORTED SUCCESS, so the published
// screenshots silently stopped updating.
const OUT = join(process.cwd(), '..', '..', '..', '..', 'docs', 'assets', 'img', 'console')

// THE OUTPUT PATH IS ASSERTED, NOT ASSUMED.
//
// This wrote to a junk directory for a full day and reported SUCCESS every
// time, because a relative path that no longer resolves still names somewhere
// writable. The published assets simply stopped updating and nothing said so.
//
// THERE IS EXACTLY ONE `docs/` IN THIS REPOSITORY, at the root. If the resolved
// path is not an existing directory under it, the run FAILS rather than
// creating a second one.
if (!existsSync(OUT)) {
  throw new Error(
    `output directory does not exist: ${OUT}\n` +
      `There is one docs/ tree in this repo, at the root. A missing path here means ` +
      `this file moved and its relative path did not — do NOT let it create the directory.`,
  )
}


const MIME: Record<string, string> = {
  '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css',
  '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.json': 'application/json',
  '.png': 'image/png', '.ico': 'image/x-icon',
}

/**
 * The six views, in the order the page tours them — the topology three times,
 * once per view of it. `pick` is the view toggle the capture presses once the
 * page is ready, and the graph's own label is what it then waits for.
 */
const VIEWS: { file: string; path: string; ready: string; pick?: string; trace?: boolean }[] = [
  { file: 'overview', path: '/overview', ready: 'Installation' },
  { file: 'topology', path: '/topology', ready: 'k8s-observe' },
  { file: 'topology-components', path: '/topology', ready: 'k8s-observe', pick: 'Components' },
  { file: 'topology-infrastructure', path: '/topology', ready: 'k8s-observe', pick: 'Infrastructure' },
  { file: 'conversations', path: '/conversations', ready: 'checkout-api is restarting' },
  { file: 'conversation', path: '/conversations/cluster-events-7c1d4e', ready: 'OOM-killed' },
  // The live trace (runtime-trace): a thinking block, a reply line and a
  // finished tool call, above a conversation that is still Working with no
  // reply yet. `trace: true` tells the loop below to push the fixed, settled
  // sequence `traceEvents` builds, through the harness's own `push`, before
  // this view is screenshotted.
  {
    file: 'conversation-trace', path: `/conversations/${TRACE_CONVERSATION}`,
    ready: 'Why is the payments deployment not rolling out?', trace: true,
  },
  // The Incident tab, on the tree's root — one interleaved timeline, three
  // members collapsed, one of which is itself a nested Coordinator's root
  // (design D-G). Selected by URL, the same way every other view here is.
  {
    file: 'incident', path: '/conversations/incident-response-4a8f21?tab=incident',
    ready: 'Coordinating triage and mitigation for the checkout-api 5xx spike.',
  },
  { file: 'queues', path: '/queues', ready: 'Queues and capacity' },
  // The Pipelines inventory rather than the kind index: the tour asks "what is
  // wired to what", and a grid of object counts does not answer it.
  { file: 'configuration', path: '/config/pipelines', ready: 'alert-triage' },
  // The one kind with no write path: what arrived, and whether it reached an
  // agent — a row per phase, so the chips read as the vocabulary they are.
  { file: 'signals', path: '/config/signals', ready: 'cluster-events-sig-7f2a1' },
]

/**
 * Screenshots the page once it has stopped changing, then writes the file.
 *
 * Pausing SMIL and disabling CSS animation is not quite enough on its own: the
 * topology view lays itself out over a frame or two, and a capture taken during
 * that produced a file that differed between runs by a few bytes — which is
 * exactly the unreadable diff this whole approach exists to avoid. So the same
 * frame has to be produced TWICE before it is believed.
 */
async function writeWhenStable(page: Page, path: string): Promise<void> {
  let previous: Buffer | null = null
  for (let attempt = 0; attempt < 12; attempt++) {
    const shot = await page.screenshot({ animations: 'disabled', caret: 'hide', scale: 'css' })
    if (previous && previous.equals(shot)) {
      await writeFile(path, shot)
      return
    }
    previous = shot
    await page.waitForTimeout(250)
  }
  throw new Error(`${path}: the view never stopped changing`)
}

interface Harness {
  url: string
  /** Writes one server-sent event to every open stream — the same one-liner
   * `e2e/support/mock.ts`'s own harness uses. Duplicated rather than shared:
   * that harness serves `e2e/support/mock.ts`'s own different fixture rows,
   * and this one serves the curated `fixture.ts` install byte-for-byte —
   * merging them would make one of the two carry the other's irrelevant
   * fixture. */
  push(event: string, data: unknown): void
  stop(): Promise<void>
}

async function startHarness(): Promise<Harness> {
  const dist = join(process.cwd(), 'dist')
  const live = new Set<ServerResponse>()

  const server: Server = createServer(async (req, res) => {
    const [path, rawQuery] = (req.url ?? '/').split('?')

    // A real stream, left open: the masthead chip settles on "live" instead of
    // painting "stream disconnected" into every screenshot.
    if (path === '/api/stream') {
      res.writeHead(200, {
        'content-type': 'text/event-stream',
        'cache-control': 'no-cache',
        connection: 'keep-alive',
      })
      res.write('event: resync\ndata: {"reason":"connected"}\n\n')
      live.add(res)
      req.on('close', () => live.delete(res))
      return
    }

    if (path.startsWith('/api/')) {
      const body = answer(path, new URLSearchParams(rawQuery ?? '')) ?? {}
      res.writeHead(200, { 'content-type': 'application/json' })
      res.end(JSON.stringify(body))
      return
    }

    const rel = normalize(path).replace(/^([/\\])+/, '')
    for (const file of [rel, 'index.html']) {
      try {
        const content = await readFile(join(dist, file))
        res.writeHead(200, { 'content-type': MIME[extname(file)] ?? 'application/octet-stream' })
        res.end(content)
        return
      } catch {
        /* SPA fallback */
      }
    }
    res.writeHead(404)
    res.end()
  })

  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  const { port } = server.address() as AddressInfo

  return {
    url: `http://127.0.0.1:${port}`,
    push(event, data) {
      for (const res of live) res.write(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`)
    },
    async stop() {
      for (const res of live) res.end()
      live.clear()
      server.closeAllConnections()
      await new Promise<void>((resolve) => server.close(() => resolve()))
    },
  }
}

test.describe.configure({ mode: 'serial' })

test('captures every console view in both themes', async ({ browser }) => {
  test.setTimeout(180_000)

  const harness = await startHarness()
  await mkdir(OUT, { recursive: true })

  try {
    for (const theme of ['light', 'dark'] as const) {
      // The console's own default is "follow the system", so the context's
      // colour scheme is all it takes — no click, no stored choice.
      const context = await browser.newContext({
        viewport: { width: WIDTH, height: WORKSPACE_HEIGHT },
        colorScheme: theme,
        // A relative age and a formatted time are both locale-dependent, and a
        // screenshot taken on another machine must be the same file.
        locale: 'en-GB',
        timezoneId: 'UTC',
        reducedMotion: 'reduce',
      })
      const page = await context.newPage()
      await page.clock.setFixedTime(NOW)
      // The site shows the console's workspace look, the build's own default
      // since task 7.4 — stated explicitly anyway, the way the switcher stores
      // a viewer's choice, so the capture survives a later install default.
      await page.addInitScript(() => {
        localStorage.setItem(
          'agentops-console-look',
          JSON.stringify({ state: { choice: 'workspace' }, version: 1 }),
        )
      })
      // Belt and braces over Playwright's `animations: 'disabled'`, which ends
      // a transition rather than preventing it. One in-flight transition on the
      // masthead button was enough to move a single antialiased pixel between
      // runs — one pixel, and every future diff would have shown a change.
      await page.addInitScript(() => {
        const css = '*,*::before,*::after{transition:none!important;animation:none!important}'
        const apply = () => {
          const style = document.createElement('style')
          style.textContent = css
          document.head.appendChild(style)
        }
        if (document.head) apply()
        else document.addEventListener('DOMContentLoaded', apply)
      })

      for (const view of VIEWS) {
        await page.setViewportSize({ width: WIDTH, height: WORKSPACE_HEIGHT })
        await page.goto(`${harness.url}${view.path}`)
        await page.getByText(view.ready, { exact: false }).first().waitFor({ timeout: 30_000 })
        if (view.trace) {
          for (const event of traceEvents(TRACE_CONVERSATION, TRACE_RUN)) harness.push('trace', event)
          // The settled end state only — the last event is a FINISHED tool
          // call, never a still-streaming thinking/text block, so there is no
          // cursor animation for `writeWhenStable` below to race.
          await page.locator('[data-testid="trace-tool"][data-state="ok"]').waitFor({ timeout: 10_000 })
        }
        if (view.pick) {
          await page.getByRole('button', { name: view.pick, exact: true }).click()
          await page.getByLabel(`topology graph, ${view.pick} view`).waitFor({ timeout: 30_000 })
        }
        await page.waitForLoadState('networkidle')
        // Text metrics change when a web font lands, and the fonts are cold in
        // the first context — measuring the layout before they arrive is how a
        // row ends up one pixel taller in one run than the next.
        await page.evaluate(() => document.fonts.ready)

        // The workspace look never scrolls the page: its panes scroll inside
        // themselves, so there is no content height to fit. Every view is the
        // same fixed window, as a viewer sees it.
        await page.setViewportSize({ width: WIDTH, height: WORKSPACE_HEIGHT })
        await page.evaluate(() => document.fonts.ready)

        // SVG animation is SMIL, which `animations: 'disabled'` does not touch.
        // Pausing alone is not enough: it freezes at whatever moment the call
        // lands, so two runs stop the traffic dashes at different offsets.
        // Rewinding to zero makes the frozen frame the same frame every time.
        await page.evaluate(() => {
          document.querySelectorAll('svg').forEach((svg) => {
            if (typeof svg.pauseAnimations !== 'function') return
            svg.pauseAnimations()
            svg.setCurrentTime(0)
          })
        })

        await writeWhenStable(page, join(OUT, `${view.file}-${theme}.png`))
      }

      await context.close()
    }
  } finally {
    await harness.stop()
  }
})
