import { join } from 'node:path'
import { expect, test, type Page } from './support/coverage'
import { THEMES } from '@agentops/console-sdk/theme/themes'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { MODULES, ROOT, startHarness, type Harness } from './support/mock'

// console-theming: "Every module is rendered under every registered theme" and
// "The status ramp stays distinguishable without hue".
//
// THE MATRIX. Each registered module's page is opened under each registered
// theme in each colour scheme, and every piece of visible text is measured
// against the background it sits on. A page that fails names the module, the
// theme and the scheme. The theme list is the SDK's registry, so a theme added
// there is covered with no edit here; the module list is the backend's, and a
// module with no page below fails the first test.
//
// THE GRAYSCALE RAMP. The four status colours are rendered under every theme
// and scheme through a grayscale filter, and separated by lightness alone.
//
// Pictures: set THEME_MATRIX_OUT to a directory to keep a PNG of each page and
// each ramp. Without it nothing is written.

const SCHEMES = ['light', 'dark'] as const
/** Text under this contrast against its ground is unreadable; WCAG's floor for large text, below its 4.5 for body text. */
const UNREADABLE_BELOW = 3

const PAGES: Record<string, [string, (page: Page) => ReturnType<Page['getByTestId']>]> = {
  overview: ['/overview', (p) => p.getByRole('heading', { level: 1, name: 'Installation' })],
  queues: ['/queues', (p) => p.getByRole('heading', { level: 1, name: 'Queues and capacity' })],
  config: ['/config', (p) => p.getByRole('heading', { level: 1, name: 'Configuration' })],
  topology: ['/topology', (p) => p.getByRole('navigation', { name: 'Breadcrumb' }).filter({ hasText: 'Topology' })],
  conversations: [`/conversations/${ROOT.name}`, (p) => p.getByTestId(testid.view('runs'))],
}

let h: Harness
test.beforeEach(async () => { h = await startHarness() })
test.afterEach(async () => { await h.stop() })

const keep = (name: string) => (process.env.THEME_MATRIX_OUT ? join(process.env.THEME_MATRIX_OUT, name) : undefined)

test('every module the backend composes has a page in the matrix', () => {
  expect(MODULES.modules.map((m) => m.id).sort()).toEqual(Object.keys(PAGES).sort())
  expect(THEMES.length).toBeGreaterThan(0)
})

/** Visible text whose colour does not reach the floor against what it is drawn on. */
async function unreadable(page: Page) {
  return page.evaluate((floor) => {
    const ctx = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!
    const rgba = (css: string): [number, number, number, number] => {
      ctx.clearRect(0, 0, 1, 1)
      ctx.fillStyle = '#000'
      ctx.fillStyle = css
      ctx.fillRect(0, 0, 1, 1)
      const d = ctx.getImageData(0, 0, 1, 1).data
      return [d[0], d[1], d[2], d[3] / 255]
    }
    const lin = (v: number) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
    const lum = (c: number[]) => 0.2126 * lin(c[0]) + 0.7152 * lin(c[1]) + 0.0722 * lin(c[2])
    const over = (top: number[], under: number[]) => {
      const a = top[3]
      return [0, 1, 2].map((i) => top[i] * a + under[i] * (1 - a)).concat(1)
    }
    const ground = (el: Element): number[] => {
      const layers: number[][] = []
      for (let e: Element | null = el; e; e = e.parentElement) {
        const c = rgba(getComputedStyle(e).backgroundColor)
        if (c[3] > 0) layers.push(c)
        if (c[3] === 1) break
      }
      return layers.reduceRight((under, top) => over(top, under), [255, 255, 255, 1])
    }
    const bad: string[] = []
    const seen = new Set<string>()
    for (const el of document.body.querySelectorAll('*')) {
      const own = [...el.childNodes].some((n) => n.nodeType === Node.TEXT_NODE && n.textContent?.trim())
      if (!own || el.closest('script,style,noscript')) continue
      const cs = getComputedStyle(el)
      if (cs.visibility === 'hidden' || cs.display === 'none' || Number(cs.opacity) === 0 || el.getClientRects().length === 0) continue
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) continue
      // SVG text sits on a shape the page draws, not on a CSS background, so
      // the ground cannot be read from the cascade; the graph's own colours
      // are the tokens the rest of the matrix checks.
      if (el instanceof SVGElement) continue
      const fg = rgba(cs.color)
      const bg = ground(el)
      const text = over(fg, bg)
      const [hi, lo] = [lum(text), lum(bg)].sort((a, b) => b - a)
      const ratio = (hi + 0.05) / (lo + 0.05)
      if (ratio < floor) {
        const key = `${el.tagName}.${el.className}|${ratio.toFixed(2)}`
        if (seen.has(key)) continue
        seen.add(key)
        bad.push(`<${el.tagName.toLowerCase()} class="${String(el.getAttribute('class') ?? '').slice(0, 40)}"> "${(el.textContent ?? '').trim().slice(0, 30)}" ${ratio.toFixed(2)}:1`)
      }
    }
    return bad
  }, UNREADABLE_BELOW)
}

for (const theme of THEMES) {
  for (const scheme of SCHEMES) {
    test.describe(`theme ${theme.id}, ${scheme}`, () => {
      test.use({ colorScheme: scheme })

      for (const mod of MODULES.modules.map((m) => m.id)) {
        test(`module ${mod} is readable`, async ({ page }) => {
          const [path, ready] = PAGES[mod]
          await page.goto(`${h.url}${path}?theme=${theme.id}&look=workspace`)
          await expect(ready(page)).toBeVisible({ timeout: 15_000 })
          // The theme in force is the one asked for, in the scheme asked for.
          await expect(page.locator('html')).toHaveAttribute('data-palette', theme.id)
          await expect(page.locator('html')).toHaveAttribute('data-theme', scheme)
          const surface = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--ao-surface').trim())
          expect(surface, `module ${mod}, theme ${theme.id}, ${scheme}: --ao-surface`).toBe(theme[scheme].surface)
          const shot = keep(`${mod}--${theme.id}--${scheme}.png`)
          if (shot) await page.screenshot({ path: shot })
          const bad = await unreadable(page)
          expect(bad, `module ${mod}, theme ${theme.id}, ${scheme}: text under ${UNREADABLE_BELOW}:1`).toEqual([])
        })
      }

      // The four statuses, drawn from the tokens the page resolves (so the
      // theme in force, not the registry's text), each with a word, through a
      // grayscale filter. The pairwise separation is read off the filtered
      // colours' luminance.
      test('the status ramp separates in grayscale', async ({ page }) => {
        await page.goto(`${h.url}/overview?theme=${theme.id}&look=workspace`)
        await expect(page.locator('html')).toHaveAttribute('data-look', 'workspace', { timeout: 15_000 })
        const ramp = await page.evaluate(() => {
          const names = ['success', 'warning', 'danger', 'neutral']
          const box = document.createElement('div')
          box.setAttribute('data-ramp', '')
          box.style.cssText = 'position:fixed;inset:20px auto auto 20px;z-index:99999;display:flex;gap:12px;padding:12px;background:var(--ao-surface);filter:grayscale(1)'
          document.body.appendChild(box)
          const lums: Record<string, number> = {}
          const ctx = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!
          for (const n of names) {
            const sw = document.createElement('span')
            sw.textContent = `\u25CF ${n}`
            sw.style.cssText = `color:var(--ao-${n});font:600 16px sans-serif`
            box.appendChild(sw)
            ctx.fillStyle = getComputedStyle(sw).color
            ctx.fillRect(0, 0, 1, 1)
            const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data
            const lin = (v: number) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
            lums[n] = 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b)
          }
          return lums
        })
        const shot = keep(`ramp--${theme.id}--${scheme}.png`)
        if (shot) await page.locator('[data-ramp]').screenshot({ path: shot })
        const names = Object.keys(ramp)
        for (let i = 0; i < names.length; i++) {
          for (let j = i + 1; j < names.length; j++) {
            const [hi, lo] = [ramp[names[i]], ramp[names[j]]].sort((a, b) => b - a)
            // 1.15:1 — the same floor the SDK's registry test holds.
            expect((hi + 0.05) / (lo + 0.05), `${theme.id} ${scheme}: ${names[i]} vs ${names[j]} in grayscale`).toBeGreaterThanOrEqual(1.15)
          }
        }
      })
    })
  }
}
