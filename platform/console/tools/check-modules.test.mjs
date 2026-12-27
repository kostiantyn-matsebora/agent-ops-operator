// The standalone module check, proven by PLANTING a violation of each rule in an
// otherwise good module and reading what the check says: it must fail, and name
// the module and the rule (and, where there is one, the file).
//
//   npm run test:tools   (node --test tools/*.test.mjs)
//
// Fixtures live under tools/.work/, inside the workspace so `react` and the SDK
// resolve exactly as they do for a real module; each case removes its own.

import assert from 'node:assert/strict'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { after, describe, it } from 'node:test'
import { fileURLToPath } from 'node:url'
import { checkModule, discover, format } from './check-modules.mjs'

const here = dirname(fileURLToPath(import.meta.url))
const WORK = join(here, '.work')

const GOOD = {
  'package.json': JSON.stringify({
    name: '@agentops/console-module-demo',
    version: '1.0.0',
    private: true,
    type: 'module',
    peerDependencies: { '@agentops/console-sdk': '^1.0.0', react: '^18.3.1', '@tanstack/react-query': '^5.62.0' },
  }),
  'src/manifest.ts': `import { defineManifest } from '@agentops/console-sdk'

export default defineManifest({
  id: 'demo',
  routes: [{ path: '/demo', page: 'Index', permission: 'read' }],
  nav: [{ label: 'Demo', to: '/demo', order: 9 }],
  permissions: ['read'],
  sdk: '^1.0.0',
  load: () => import('./pages'),
})
`,
  'src/pages.tsx': `import { useSession } from '@agentops/console-sdk'
import styles from './demo.module.css'

export const Index = () => {
  const session = useSession()
  return <p className={styles.root}>{String(session.data?.identity)}</p>
}
`,
  'src/demo.module.css': '.root { color: var(--ao-text); }\n',
}

let n = 0
const made = []

/** Writes the good module with `edits` applied (a path -> text, or null to delete), and checks it. */
async function plant(edits = {}) {
  const dir = join(WORK, `case-${n++}`, 'ui')
  made.push(dirname(dir))
  /** @type {Record<string, string | null>} */
  const files = { ...GOOD, ...edits }
  for (const [path, text] of Object.entries(files)) {
    if (text === null) continue
    mkdirSync(dirname(join(dir, path)), { recursive: true })
    writeFileSync(join(dir, path), text)
  }
  return (await checkModule('demo', dir)).map((v) => ({ ...v, line: format(v) }))
}

const has = (found, rule, needle) =>
  assert.ok(
    found.some((v) => v.module === 'demo' && v.rule === rule && v.line.startsWith(`module demo: rule ${rule}:`) && v.message.includes(needle)),
    `expected module demo, rule ${rule}, naming ${needle}; got:\n${found.map((v) => v.line).join('\n') || '(nothing)'}`,
  )

after(() => rmSync(WORK, { recursive: true, force: true }))

describe('a module that follows the rules', () => {
  it('builds alone and passes', async () => {
    assert.deepEqual((await plant()).map((v) => v.line), [])
  })
})

describe('rule a: one workspace package, shared libraries as peers', () => {
  it('fails a shared library declared as a dependency', async () => {
    const pkg = JSON.parse(GOOD['package.json'])
    pkg.dependencies = { react: '^18.3.1' }
    has(await plant({ 'package.json': JSON.stringify(pkg) }), 'a', 'react is a dependency')
  })

  it('fails a shared library the source imports but the manifest does not declare a peer, and one bundled into the output', async () => {
    const pkg = JSON.parse(GOOD['package.json'])
    delete pkg.peerDependencies.react
    const found = await plant({ 'package.json': JSON.stringify(pkg) })
    has(found, 'a', 'the source imports react but it is not a peer dependency')
    has(found, 'a', 'build output: react is bundled')
  })

  it('fails a package that is not named for its module', async () => {
    const pkg = { ...JSON.parse(GOOD['package.json']), name: 'something-else' }
    has(await plant({ 'package.json': JSON.stringify(pkg) }), 'a', '"something-else"')
  })
})

describe('rule b: a module imports only the SDK', () => {
  it('fails an import of another module, naming both', async () => {
    const found = await plant({
      'src/pages.tsx': GOOD['src/pages.tsx'] + `\nexport { thread } from '../../../conversations/ui/src/thread'\n`,
    })
    has(found, 'b', 'pages.tsx: module demo imports module conversations')
  })

  it('fails an import of shell internals', async () => {
    const found = await plant({ 'src/pages.tsx': GOOD['src/pages.tsx'] + `\nexport { x } from '@agentops/console-shell'\n` })
    has(found, 'b', 'pages.tsx: module demo imports shell internals')
  })

  it('fails the build when the build itself reaches the shell, with no import the static scan could name', async () => {
    // A bare package name that resolves into the shell: the static rule cannot
    // know it is the shell, the isolated build can.
    const found = await plant({ 'src/pages.tsx': GOOD['src/pages.tsx'] + `\nimport '@agentops/console-shell/package.json'\n` })
    has(found, 'b', 'outside the module')
  })
})

describe('rule c: self-contained styles, tokens only', () => {
  it('fails a global stylesheet and a side-effect import of it', async () => {
    const found = await plant({
      'src/global.css': 'body { margin: 0 }\n',
      'src/pages.tsx': `import './global.css'\n` + GOOD['src/pages.tsx'],
    })
    has(found, 'c', 'global.css: global stylesheet')
    has(found, 'c', `pages.tsx: imports a stylesheet for its side effect (./global.css)`)
    has(found, 'c', 'global.css: rule "body" targets an element outside')
  })

  it('fails a CSS module rule that escapes with :global or targets the root', async () => {
    const found = await plant({ 'src/demo.module.css': ':global(.pf-v6-c-button) { margin: 0 }\n:root { --x: 1 }\n' })
    has(found, 'c', 'escapes the module with :global')
    has(found, 'c', 'rule ":root" targets an element outside')
  })

  it('fails a colour written literally, in a stylesheet and in a component', async () => {
    const found = await plant({
      'src/demo.module.css': '.root { color: #ff0000; background: rgb(1, 2, 3) }\n',
      'src/pages.tsx': GOOD['src/pages.tsx'].replace('<p className', '<p style={{ color: "#00ff00" }} className'),
    })
    has(found, 'c', 'demo.module.css: a colour is written literally')
    has(found, 'c', 'pages.tsx: a colour is written literally')
  })
})

describe('rule c: the theme contract is the only source of colour', () => {
  it('fails a literal colour naming the module and the file', async () => {
    const found = await plant({ 'src/demo.module.css': '.root { color: #123456 }\n' })
    has(found, 'c', 'demo.module.css: a colour is written literally')
    assert.ok(found.some((v) => v.line === 'module demo: rule c: demo.module.css: a colour is written literally; take it from a theme token'), found.map((v) => v.line).join('\n'))
  })

  it('fails a custom property defined outside the contract, in a stylesheet and in a component', async () => {
    const found = await plant({
      'src/demo.module.css': '.root { --demo-ink: var(--ao-text); color: var(--demo-ink) }\n',
      'src/pages.tsx': GOOD['src/pages.tsx'].replace('<p className', `<p style={{ '--demo-gap': '4px' } as never} className`),
    })
    has(found, 'c', 'demo.module.css: --demo-ink is defined here and is not a theme token')
    has(found, 'c', 'pages.tsx: --demo-gap is defined here and is not a theme token')
  })

  it('fails a property set from script, and a contract-looking name the contract does not have', async () => {
    const found = await plant({
      'src/pages.tsx': GOOD['src/pages.tsx'] + `\nexport const f = (e: HTMLElement) => e.style.setProperty('--demo-x', '1')\n`,
      'src/demo.module.css': '.root { color: var(--ao-sparkle) }\n',
    })
    has(found, 'c', 'pages.tsx: --demo-x is defined here')
    has(found, 'c', 'demo.module.css: --ao-sparkle is read here and is not a theme token')
  })

  it('passes a module that reads only contract tokens', async () => {
    assert.deepEqual((await plant({ 'src/demo.module.css': '.root { color: var(--ao-danger); border: 1px solid var(--ao-border) }\n' })).map((v) => v.line), [])
  })
})

describe('rule d: the manifest declares, the shell owns the router', () => {
  it('fails a module that creates a router', async () => {
    const found = await plant({
      'src/pages.tsx': `import { createBrowserRouter } from 'react-router-dom'\n` + GOOD['src/pages.tsx'] + `\nexport const r = createBrowserRouter([])\n`,
      'package.json': JSON.stringify({ ...JSON.parse(GOOD['package.json']), peerDependencies: { ...JSON.parse(GOOD['package.json']).peerDependencies, 'react-router-dom': '^7.0.0' } }),
    })
    has(found, 'd', 'pages.tsx: creates a router')
  })

  it('fails a module that writes the address bar itself', async () => {
    has(await plant({ 'src/pages.tsx': GOOD['src/pages.tsx'] + `\nexport const go = () => window.history.pushState({}, '', '/x')\n` }), 'd', 'changes the address bar')
  })

  it('fails a module with no manifest, and a manifest whose id is not the module', async () => {
    has(await plant({ 'src/manifest.ts': null }), 'd', 'the module has no manifest')
    has(await plant({ 'src/manifest.ts': GOOD['src/manifest.ts'].replace("id: 'demo'", "id: 'other'") }), 'd', 'the manifest id is "other"')
  })

  it('fails a manifest whose load is not a dynamic import, so the module is not a separate chunk', async () => {
    const eager = GOOD['src/manifest.ts'].replace("load: () => import('./pages')", 'load: async () => ({})')
    has(await plant({ 'src/manifest.ts': eager }), 'd', 'load does not return a dynamic import')
  })
})

describe('rule e: state and data through the SDK', () => {
  it('fails a private live-update connection', async () => {
    has(await plant({ 'src/pages.tsx': GOOD['src/pages.tsx'] + `\nexport const es = () => new EventSource('/api/stream')\n` }), 'e', 'pages.tsx: opens its own connection')
  })

  it('fails a direct fetch and a store of its own', async () => {
    const found = await plant({
      'src/pages.tsx': `import { create } from 'zustand'\n` + GOOD['src/pages.tsx'] + `\nexport const f = () => fetch('/api/demo/x')\nexport const s = create(() => ({}))\n`,
    })
    has(found, 'e', 'pages.tsx: keeps a store of its own (zustand)')
    has(found, 'e', 'pages.tsx: opens its own connection or query client (fetch(')
  })
})

describe('a module that does not build alone', () => {
  it('fails and names the module', async () => {
    const found = await plant({ 'src/pages.tsx': GOOD['src/pages.tsx'] + `\nimport './not-there'\n` })
    has(found, 'build', 'does not build alone')
  })
})

describe('discovery', () => {
  it('finds nothing where no module UI exists', () => {
    assert.deepEqual(discover(join(WORK, 'absent')), [])
  })
})
