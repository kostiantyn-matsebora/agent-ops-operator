import { describe, expect, it } from 'vitest'
import { ruleB, sdkViolations, specifiers } from '../../../tools/lib/rules.mjs'

// THE LAYER BOUNDARY, ASSERTED RATHER THAN STATED (design D2).
//
//   1. model/ imports no component library, no stylesheet and no look — in the
//      SDK and in every module.
//   2. A look never imports the API client (`api/endpoints`, in the SDK).
//   3. A look never imports another look. looks/shared/ is the one folder two
//      looks may share, and it imports no look either.
//   4. The SDK imports no module, no look and no shell (console-modules).
//   5. A module imports only the SDK: never shell internals, never another
//      module (rule b). Rules a, c, d and e, and the standalone build, are
//      tools/check-modules.mjs's; the patterns live in tools/lib/rules.mjs, once.
//
// Walked over the real import graph of src/, read at build time the way
// Text.test.tsx reads it, so this needs no Node types.

type Sources = Record<string, string>

/** Packages that draw: a model file importing one is presentation in the model. */
const PRESENTATION = [/^@patternfly\//, /^react-dom(\/|$)/, /^react-markdown$/, /^rehype-/, /^remark-/, /^highlight\.js/, /^victory/]
/** The API client: the one door to the console backend's routes, which a look never opens. */
const ENDPOINTS = '@agentops/console-sdk/api/endpoints'
const STYLESHEET = /\.(css|scss|sass|less)(\?|$)/

function normalize(parts: string[]): string {
  const out: string[] = []
  for (const p of parts) {
    if (p === '..') out.pop()
    else if (p !== '.' && p !== '') out.push(p)
  }
  return out.join('/')
}

/** A relative specifier as a path under src/, or undefined for a package. */
function resolve(from: string, spec: string, files: Set<string>): string | undefined {
  if (!spec.startsWith('.')) return undefined
  const bare = spec.split('?')[0]
  const base = normalize([...from.split('/').slice(0, -1), ...bare.split('/')])
  for (const candidate of [base, `${base}.ts`, `${base}.tsx`, `${base}/index.ts`, `${base}/index.tsx`]) {
    if (files.has(candidate)) return candidate
  }
  return base
}

/** looks/<name>/… → name. A file directly under looks/ is the seam, not a look. */
function lookOf(path: string): string | undefined {
  const m = /^looks\/([^/]+)\//.exec(path)
  return m ? m[1] : undefined
}

const isTest = (path: string) => /\.test\.tsx?$/.test(path)

/** Every boundary violation in a set of sources keyed by their path under src/. */
export function violations(sources: Sources): string[] {
  const files = new Set(Object.keys(sources))
  const found: string[] = []
  for (const [file, body] of Object.entries(sources)) {
    const inModel = file.startsWith('model/')
    const look = lookOf(file)
    if (inModel && file.endsWith('.tsx') && !isTest(file)) found.push(`${file}: model file holds JSX`)
    for (const spec of specifiers(body)) {
      const target = resolve(file, spec, files)
      if (inModel) {
        if (PRESENTATION.some((re) => re.test(spec))) found.push(`${file}: model imports component library ${spec}`)
        if (STYLESHEET.test(spec)) found.push(`${file}: model imports stylesheet ${spec}`)
        if (target?.startsWith('looks/')) found.push(`${file}: model imports look ${spec}`)
      }
      if (look && spec === ENDPOINTS) found.push(`${file}: look imports api/endpoints`)
      if (look && target) {
        const other = lookOf(target)
        if (other && other !== look && other !== 'shared') found.push(`${file}: look ${look} imports look ${other} (${spec})`)
      }
    }
  }
  return found.sort()
}

const raw = import.meta.glob('./**/*.{ts,tsx}', { eager: true, query: '?raw', import: 'default' }) as Sources
const tree: Sources = Object.fromEntries(Object.entries(raw).map(([k, v]) => [k.replace(/^\.\//, ''), v]))

// The SDK's sources and every module's, keyed by their path under their own src/.
const sdkRaw = import.meta.glob('../../sdk/src/**/*.{ts,tsx}', { eager: true, query: '?raw', import: 'default' }) as Sources
const sdkTree: Sources = Object.fromEntries(Object.entries(sdkRaw).map(([k, v]) => [k.replace('../../sdk/src/', ''), v]))
const moduleRaw = import.meta.glob('../../../modules/*/ui/src/**/*.{ts,tsx}', { eager: true, query: '?raw', import: 'default' }) as Sources
const moduleTrees: Record<string, Sources> = {}
for (const [k, v] of Object.entries(moduleRaw)) {
  const m = /modules\/([^/]+)\/ui\/src\/(.*)$/.exec(k)!
  ;(moduleTrees[m[1]] ??= {})[m[2]] = v
}

describe('the layer boundary', () => {
  it('reads every source tree', () => {
    // A glob that matched nothing would make every assertion below vacuous.
    expect(Object.keys(tree).length).toBeGreaterThan(30)
    expect(tree['looks/registry.ts']).toBeDefined()
    expect(Object.keys(sdkTree).length).toBeGreaterThan(100)
    expect(Object.keys(moduleTrees).sort()).toEqual(['config', 'conversations', 'overview', 'queues', 'topology'])
  })

  it('holds across the shell, the SDK and every module', () => {
    expect(violations(tree)).toEqual([])
    expect(violations(sdkTree)).toEqual([])
    for (const [id, files] of Object.entries(moduleTrees)) expect(violations(files), id).toEqual([])
  })

  it('holds for the SDK: it imports no module, no look and no shell', () => {
    // A glob that matched nothing would make the assertion vacuous.
    expect(Object.keys(sdkTree)).toContain('index.ts')
    expect(sdkViolations(sdkTree)).toEqual([])
  })

  it('holds for every module: it imports only the SDK', () => {
    for (const [id, files] of Object.entries(moduleTrees)) expect(ruleB(id, files), id).toEqual([])
  })

})

describe('the boundary check itself', () => {
  const ok = { 'api/types.ts': '', 'looks/shared/LookSwitcher.tsx': '', 'looks/workspace/x.ts': '' }

  it('names a model file that imports a component library, a stylesheet or a look', () => {
    expect(
      violations({
        ...ok,
        'model/a.ts': "import { Button } from '@patternfly/react-core'",
        'model/b.ts': "import './b.css'",
        'model/c.ts': "import {\n  x,\n} from '../looks/workspace/x'",
        'model/d.ts': "export { y } from 'react-markdown'",
      }),
    ).toEqual([
      'model/a.ts: model imports component library @patternfly/react-core',
      'model/b.ts: model imports stylesheet ./b.css',
      'model/c.ts: model imports look ../looks/workspace/x',
      'model/d.ts: model imports component library react-markdown',
    ])
  })

  it('names a model file that holds JSX', () => {
    expect(violations({ 'model/Card.tsx': '' })).toEqual(['model/Card.tsx: model file holds JSX'])
  })

  it('lets a model import react, the api and other model files', () => {
    expect(
      violations({
        ...ok,
        'model/a.ts': "import { useState } from 'react'\nimport type { Session } from '../api/types'\nimport { b } from './b'",
        'model/b.ts': '',
        'model/a.test.tsx': "import { renderHook } from '@testing-library/react'",
      }),
    ).toEqual([])
  })

  it('names a look that imports another look, lazily or not, but not one that imports shared', () => {
    expect(
      violations({
        ...ok,
        'looks/classic/a.tsx': "import { x } from '../workspace/x'\nimport { L } from '../shared/LookSwitcher'",
        'looks/classic/b.tsx': "const m = import('../workspace/x')",
        'looks/shared/c.tsx': "import { x } from '../workspace/x'",
      }),
    ).toEqual([
      'looks/classic/a.tsx: look classic imports look workspace (../workspace/x)',
      'looks/classic/b.tsx: look classic imports look workspace (../workspace/x)',
      'looks/shared/c.tsx: look shared imports look workspace (../workspace/x)',
    ])
  })

  it('names every look that imports the API client, classic included', () => {
    expect(
      violations({
        ...ok,
        'looks/workspace/y.tsx': "import { api } from '@agentops/console-sdk/api/endpoints'\nimport type { S } from '@agentops/console-sdk/api/types'",
        'looks/classic/App.tsx': "import { api } from '@agentops/console-sdk/api/endpoints'",
      }),
    ).toEqual(['looks/classic/App.tsx: look imports api/endpoints', 'looks/workspace/y.tsx: look imports api/endpoints'])
  })

  it('ignores an import mentioned only in a comment', () => {
    expect(violations({ ...ok, 'model/a.ts': "// import { Button } from '@patternfly/react-core'\n/* import 'x.css' */" })).toEqual([])
  })
})

describe('the SDK rule, planted', () => {
  it('names an SDK file that imports a module, a look or the shell, or leaves its package', () => {
    expect(
      sdkViolations({
        'index.ts': "export * from './live'",
        'live.ts': '',
        'a.ts': "import { x } from '@agentops/console-shell'",
        'b.ts': "import { y } from '@agentops/console-module-queues'",
        'c.ts': "import { z } from '../../shell/src/looks/workspace/x'",
        'd.ts': "const m = import('../../../modules/conversations/ui/src/page')",
        'e.ts': "import { w } from '../../other/x'",
        'f.ts': "import { v } from './looks/classic/x'",
      }),
    ).toEqual([
      'a.ts: SDK imports the shell or a look (@agentops/console-shell)',
      'b.ts: SDK imports module queues (@agentops/console-module-queues)',
      'c.ts: SDK imports the shell or a look (../../shell/src/looks/workspace/x)',
      'd.ts: SDK imports module conversations (../../../modules/conversations/ui/src/page)',
      'e.ts: SDK imports outside its package (../../other/x)',
      'f.ts: SDK imports a look (./looks/classic/x)',
    ])
  })

  it('lets the SDK import react, the query library and its own files', () => {
    expect(
      sdkViolations({
        'a.ts': "import { useQuery } from '@tanstack/react-query'\nimport { b } from './b'\nimport pkg from '../package.json'",
        'b.ts': '',
      }),
    ).toEqual([])
  })
})

describe('rule b, planted', () => {
  it('names a module file that imports another module, by relative path or by package', () => {
    expect(
      ruleB('queues', {
        'pages/Index.tsx': "import { x } from '../../../conversations/ui/src/thread'\nimport { y } from '@agentops/console-module-topology'",
        'manifest.ts': "import { SDK } from '@agentops/console-sdk'",
      }),
    ).toEqual([
      'pages/Index.tsx: module queues imports module conversations (../../../conversations/ui/src/thread)',
      'pages/Index.tsx: module queues imports module topology (@agentops/console-module-topology)',
    ])
  })

  it('names a module file that imports shell internals', () => {
    expect(
      ruleB('overview', {
        'a.ts': "import { useShell } from '@agentops/console-shell'",
        'pages/b.ts': "import { c } from '../../../../../ui/shell/src/looks/registry'",
      }),
    ).toEqual([
      'a.ts: module overview imports shell internals (@agentops/console-shell)',
      'pages/b.ts: module overview imports shell internals (../../../../../ui/shell/src/looks/registry)',
    ])
  })

  it('lets a module import the SDK, its peers, its own files and its package.json', () => {
    expect(
      ruleB('config', {
        'a.ts': "import { request } from '@agentops/console-sdk'\nimport { Button } from '@patternfly/react-core'\nimport { b } from './pages/b'\nimport pkg from '../package.json'",
        'pages/b.ts': "import { a } from '../a'",
      }),
    ).toEqual([])
  })
})
