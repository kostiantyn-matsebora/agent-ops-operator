import { describe, expect, it } from 'vitest'
import { BUILTIN_ICONS } from './builtin'

/**
 * This is the automated stand-in for the real-cluster screenshots
 * (entity-icons tasks.md 23.2/23.3): a screenshot shows a human reader that
 * two icons differ, this test shows the same fact structurally, on every
 * commit, for every name the screenshots cannot all re-cover by hand.
 *
 * Grouping mirrors design.md's D-8 product table exactly, so a renamed or
 * regrouped object here is a deliberate design.md edit, never a drift.
 */
const PRODUCT_GROUPS: Record<string, string[]> = {
  kubernetes: [
    'k8s-observe',
    'k8s-operate',
    'k8s-observe-pipeline',
    'k8s-engineer',
    'k8s-api',
    'k8s-observability',
    'k8s-admin-toolset',
    'k8s-events',
    'cluster-events',
  ],
  'home-assistant': [
    'ha-control',
    'ha-ops',
    'ha-user',
    'ha-operator',
    'ha-api',
    'ha-admin-api',
    'ha-observability',
    'ha-actions',
    'ha-admin-toolset',
    'home-assistant-signal',
    'ha-logs',
  ],
  prometheus: ['prometheus-api', 'prometheus-observability'],
  alertmanager: [
    'alert-investigate',
    'alert-investigator-profile',
    'alertmanager',
    'alert-source',
  ],
  pulse: [
    'pulse-observer-capability',
    'pulse-operator-capability',
    'pulse-observer-profile',
    'pulse-operator-profile',
    'pulse-observer-mcp',
    'pulse-operator-mcp',
    'pulse-observability',
    'pulse-admin-toolset',
    'pulse-signal',
    'pulse-alerts',
  ],
  telegram: ['telegram-channel', 'telegram-adapter', 'telegram-signal', 'telegram-source'],
  claude: ['claude-runtime', 'claude-cli-runtime'],
  ollama: ['ollama-runtime'],
  copilot: ['copilot-runtime'],
  pi: ['pi-runtime'],
  'agent-ops': [
    'coordinator-profile',
    'reaper-profile',
    'reaper-capability',
    'default-runtime',
    'console-channel',
    'console-adapter',
    'console-signal',
    'reaper-cron',
    'console-source',
    'reaper-sweep',
    'coordinator-root',
    'coordinate-config',
    'agentops-edit',
    'agentops-observe',
  ],
}

const PRODUCT_MARKS = [
  'k8s-mark',
  'home-assistant-mark',
  'prometheus-mark',
  'alertmanager-mark',
  'pulse-mark',
  'telegram-mark',
  'claude-mark',
  'pi-mark',
  'ollama-mark',
  'copilot-mark',
  'agent-ops-mark',
]

const KIND_DEFAULTS = [
  'pipeline',
  'coordinator',
  'agent-capability',
  'agent-profile',
  'agent-runtime',
  'channel',
  'channel-adapter',
  'signal-source',
  'signal-adapter',
  'signal',
  'conversation',
  'mcp-toolset',
  'mcp-config',
]

const SHIPPED_NAMES = Object.values(PRODUCT_GROUPS).flat()

describe('BUILTIN_ICONS product+role distinctness (D-8)', () => {
  it('declares a path for every shipped name the design doc maps', () => {
    for (const name of [...SHIPPED_NAMES, ...PRODUCT_MARKS, ...KIND_DEFAULTS]) {
      expect(BUILTIN_ICONS[name], `BUILTIN_ICONS is missing "${name}"`).toBeTypeOf('string')
      expect(BUILTIN_ICONS[name].length, `"${name}" has an empty path`).toBeGreaterThan(0)
    }
  })

  it.each(Object.entries(PRODUCT_GROUPS))(
    'gives every %s object its own path, none repeated within the product',
    (_product, members) => {
      const seen = new Map<string, string>()
      for (const name of members) {
        const path = BUILTIN_ICONS[name]
        const twin = seen.get(path)
        expect(twin, `"${name}" renders identically to "${twin}"`).toBeUndefined()
        seen.set(path, name)
      }
    },
  )

  it('never repeats a path across the whole 59-member shipped set', () => {
    const seen = new Map<string, string>()
    for (const name of SHIPPED_NAMES) {
      const path = BUILTIN_ICONS[name]
      const twin = seen.get(path)
      expect(twin, `"${name}" renders identically to "${twin}"`).toBeUndefined()
      seen.set(path, name)
    }
  })

  it('never lets a shipped object fall back onto a kind default\'s own path', () => {
    const kindPaths = new Set(KIND_DEFAULTS.map((name) => BUILTIN_ICONS[name]))
    for (const name of SHIPPED_NAMES) {
      expect(
        kindPaths.has(BUILTIN_ICONS[name]),
        `"${name}" renders identically to a kind default`,
      ).toBe(false)
    }
  })

  it('gives every product mark its own path, distinct from every other mark', () => {
    const seen = new Map<string, string>()
    for (const name of PRODUCT_MARKS) {
      const path = BUILTIN_ICONS[name]
      const twin = seen.get(path)
      expect(twin, `"${name}" renders identically to "${twin}"`).toBeUndefined()
      seen.set(path, name)
    }
  })
})
