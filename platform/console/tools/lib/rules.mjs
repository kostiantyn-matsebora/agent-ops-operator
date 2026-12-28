// THE CONSOLE FRONTEND'S STATIC RULES, as pure functions over sources held in
// memory: a map of path -> text. Two callers share them and no one else may
// re-state them —
//
//   * ui/shell/src/boundary.test.ts  (the layer boundary, vitest)
//   * tools/check-modules.mjs        (the standalone module check, Node)
//
// A rule that a planted violation must fail is a rule a test can reach, so each
// takes its inputs as data (design D6: "the boundary test is generalised, not
// dropped"; console-modules: "A check builds each module standalone").

import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

/** Strips comments, so a sentence that mentions an import is not one. */
export function code(body) {
  return body.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:'"])\/\/.*$/gm, '$1')
}

const SPECIFIER = [
  /(?:^|[\s;])(?:import|export)\s[^'"`;]*?\bfrom\s*['"]([^'"]+)['"]/g, // import x from 'y', export { x } from 'y'
  /(?:^|[\s;])import\s*['"]([^'"]+)['"]/g, // import 'side-effect.css'
  /\bimport\(\s*['"]([^'"]+)['"]\s*\)/g, // import('lazy')
]

/** Every module specifier a source names, comments excluded. */
export function specifiers(body) {
  const text = code(body)
  return SPECIFIER.flatMap((re) => [...text.matchAll(re)].map((m) => m[1]))
}

/** Specifiers of the side-effect form only: `import './x.css'`. */
export function sideEffectImports(body) {
  return [...code(body).matchAll(SPECIFIER[1])].map((m) => m[1])
}

/**
 * Where a relative specifier lands, relative to the package root: `{ path }`
 * inside it, or `{ escapes: 'a/b' }` — the path BELOW the root it climbed to —
 * when it leaves. Package specifiers are `undefined`.
 */
export function landing(from, spec) {
  if (!spec.startsWith('.')) return undefined
  const out = []
  let escapes = false
  const trail = []
  for (const p of [...from.split('/').slice(0, -1), ...spec.split('?')[0].split('/')]) {
    if (p === '..') {
      if (out.length > 0) out.pop()
      else escapes = true, trail.push('..')
    } else if (p !== '.' && p !== '') {
      out.push(p)
    }
  }
  return escapes ? { escapes: [...trail, ...out].join('/') } : { path: out.join('/') }
}

export const SDK_PACKAGE = '@agentops/console-sdk'
export const SHELL_PACKAGE_RE = /^@agentops\/console-shell(\/|$)/
const MODULE_PACKAGE_RE = /^@agentops\/console-module-([a-z0-9-]+)(\/|$)/

/**
 * Names what a specifier reaches that a package must not: a shell, a look or a
 * module (other than `self`). The text is a relative path's directory trail, so
 * `../../../queues/ui/src/x` is a module and `../../shell/src/y` is the shell.
 */
function foreignTarget(spec, trail, self) {
  if (SHELL_PACKAGE_RE.test(spec)) return { kind: 'shell', name: 'shell' }
  const pm = MODULE_PACKAGE_RE.exec(spec)
  if (pm && pm[1] !== self) return { kind: 'module', name: pm[1] }
  if (trail === undefined) return undefined
  const viaModules = /(?:^|\/)modules\/([^/]+)\/ui(?:\/|$)/.exec(trail) ?? /(?:^|\/)([^/.][^/]*)\/ui\/src(?:\/|$)/.exec(trail)
  if (viaModules && viaModules[1] !== self) return { kind: 'module', name: viaModules[1] }
  if (/(?:^|\/)shell(?:\/|$)/.test(trail) || /(?:^|\/)looks\//.test(trail)) return { kind: 'shell', name: 'shell' }
  return { kind: 'outside', name: trail }
}

/**
 * THE SDK RULE: the SDK imports no module, no look and no shell, and nothing
 * outside its own package. `files` is path-under-sdk/src -> text.
 */
export function sdkViolations(files) {
  const found = []
  for (const [file, body] of Object.entries(files)) {
    for (const spec of specifiers(body)) {
      const land = landing(file, spec)
      const t = foreignTarget(spec, land?.escapes, undefined)
      if (t?.kind === 'shell') found.push(`${file}: SDK imports the shell or a look (${spec})`)
      else if (t?.kind === 'module') found.push(`${file}: SDK imports module ${t.name} (${spec})`)
      else if (land?.escapes !== undefined && !isOwnPackageJson(file, spec)) found.push(`${file}: SDK imports outside its package (${spec})`)
      else if (/(^|\/)looks\//.test(land?.path ?? '')) found.push(`${file}: SDK imports a look (${spec})`)
    }
  }
  return found.sort((a, b) => a.localeCompare(b))
}

/**
 * RULE B: a module imports only the SDK (and its own files and declared peers).
 * `files` is path-under-the-module's-ui/src -> text. Each entry names the module
 * and the file, and for a cross-module import both modules.
 */
export function ruleB(id, files) {
  const found = []
  for (const [file, body] of Object.entries(files)) {
    for (const spec of specifiers(body)) {
      const land = landing(file, spec)
      // `file` sits under src/, so one `..` above src is still inside the package.
      const t = foreignTarget(spec, land?.escapes, id)
      if (t?.kind === 'module') found.push(`${file}: module ${id} imports module ${t.name} (${spec})`)
      else if (t?.kind === 'shell') found.push(`${file}: module ${id} imports shell internals (${spec})`)
      else if (t?.kind === 'outside' && !isOwnPackageJson(file, spec)) {
        found.push(`${file}: module ${id} imports outside its package (${spec})`)
      }
    }
  }
  return found.sort((a, b) => a.localeCompare(b))
}

/** `src/x.ts` may read its own package's `package.json`, one level above src/ and nothing else there. */
function isOwnPackageJson(file, spec) {
  const depth = file.split('/').length - 1 // directories below src/
  const parts = spec.split('/')
  const ups = parts.filter((p) => p === '..').length
  return ups === depth + 1 && parts.slice(ups).join('/') === 'package.json'
}

/** The shared libraries: component library, UI framework, router, query library. */
export const SHARED_LIBRARIES = [
  'react', 'react-dom', '@patternfly/react-core', '@patternfly/react-table', '@patternfly/react-icons',
  '@patternfly/react-charts', 'react-router', 'react-router-dom', '@tanstack/react-query',
]

/** The package name a specifier imports from: `@a/b/c` -> `@a/b`, `a/b` -> `a`. */
export function packageOf(spec) {
  if (spec.startsWith('.') || spec.startsWith('/')) return undefined
  const parts = spec.split('/')
  return spec.startsWith('@') ? parts.slice(0, 2).join('/') : parts[0]
}

const isSource = (file) => /\.(ts|tsx)$/.test(file) && !/\.test\.(ts|tsx)$/.test(file) && !file.startsWith('__')

/**
 * RULE A: one workspace package per module with the shared libraries as peers.
 * `pkg` is the parsed package.json, `files` the module's src.
 */
export function ruleA(id, pkg, files) {
  const found = []
  const peers = pkg.peerDependencies ?? {}
  const deps = { ...(pkg.dependencies ?? {}) }
  if (pkg.name !== `@agentops/console-module-${id}`) {
    found.push(`package.json: the package is named ${JSON.stringify(pkg.name)}, not "@agentops/console-module-${id}"`)
  }
  for (const lib of SHARED_LIBRARIES) {
    if (lib in deps) found.push(`package.json: ${lib} is a dependency; a shared library is a peer dependency, never bundled`)
  }
  if (SDK_PACKAGE in deps) found.push(`package.json: ${SDK_PACKAGE} is a dependency; the SDK is a peer dependency`)
  if (!(SDK_PACKAGE in peers)) found.push(`package.json: ${SDK_PACKAGE} is not a peer dependency`)
  const used = new Set()
  for (const [file, body] of Object.entries(files)) {
    if (!isSource(file)) continue
    for (const spec of specifiers(body)) {
      const pkgName = packageOf(spec)
      if (pkgName && SHARED_LIBRARIES.includes(pkgName)) used.add(pkgName)
    }
  }
  if (!used.has('react') && Object.keys(files).some(isSource) && Object.keys(files).some((f) => f.endsWith('.tsx'))) used.add('react')
  for (const lib of used) {
    if (!(lib in peers)) found.push(`package.json: the source imports ${lib} but it is not a peer dependency`)
  }
  return found.sort((a, b) => a.localeCompare(b))
}

/**
 * THE THEME CONTRACT'S custom properties, read from the SDK's own list
 * (ui/sdk/src/tokens.ts, TOKEN_GROUPS) so the check and the SDK cannot name two
 * contracts. A property outside this list is private to whoever defines it.
 */
export const CONTRACT_PROPERTIES = (() => {
  const here = dirname(fileURLToPath(import.meta.url))
  const text = readFileSync(join(here, '..', '..', 'ui', 'sdk', 'src', 'tokens.ts'), 'utf8')
  const groups = /TOKEN_GROUPS\s*=\s*\{([\s\S]*?)\}\s*as const/.exec(text)
  if (!groups) throw new Error('tools/lib/rules.mjs: TOKEN_GROUPS not found in ui/sdk/src/tokens.ts')
  return new Set([...groups[1].matchAll(/'([a-z-]+)'/g)].map((m) => `--ao-${m[1]}`))
})()

const DEFINES_IN_CSS = /(?:^|[;{\s])(--[\w-]+)\s*:/g
const DEFINES_IN_TS = [/['"`](--[\w-]+)['"`]\s*:/g, /setProperty\(\s*['"`](--[\w-]+)/g]
const READS_AO = /var\(\s*(--ao-[\w-]+)/g

/** The custom properties a source DEFINES that the contract does not name, and the `--ao-*` it reads that the contract does not name. */
function privateProperties(body, isCss) {
  const text = code(body)
  const defined = (isCss ? [DEFINES_IN_CSS] : DEFINES_IN_TS).flatMap((re) => [...text.matchAll(re)].map((m) => m[1]))
  const out = []
  for (const p of new Set(defined)) {
    if (!CONTRACT_PROPERTIES.has(p)) out.push(`${p} is defined here and is not a theme token; a module takes its colour from the contract and defines no custom property`)
  }
  for (const m of text.matchAll(READS_AO)) {
    if (!CONTRACT_PROPERTIES.has(m[1]) && !defined.includes(m[1])) out.push(`${m[1]} is read here and is not a theme token`)
  }
  return [...new Set(out)]
}

const COLOUR = /#[0-9a-fA-F]{3,8}\b|\b(?:rgb|rgba|hsl|hsla|oklch|oklab|lab|lch|hwb)\s*\(/g
const SIDE_EFFECT_STYLE = /\.(css|scss|sass|less)(\?|$)/

/** The `{ … }` bodies and selectors of a stylesheet, roughly: selector text before each `{`. */
function selectors(css) {
  const text = css.replace(/\/\*[\s\S]*?\*\//g, '')
  return [...text.matchAll(/([^{}]+)\{/g)].map((m) => m[1].trim()).filter((s) => s && !s.startsWith('@'))
}

/**
 * RULE C: styles are self-contained and use tokens only. A stylesheet is a CSS
 * module (`*.module.css`) imported for its bindings, never for its side effect;
 * no selector targets an element outside the module's own root; no colour is
 * written literally.
 */
export function ruleC(files) {
  const found = []
  for (const [file, body] of Object.entries(files)) {
    if (/\.test\.(ts|tsx)$/.test(file)) continue
    if (/\.(css|scss|sass|less)$/.test(file)) {
      if (!/\.module\.(css|scss|sass|less)$/.test(file)) found.push(`${file}: global stylesheet; a module's styles are a CSS module (*.module.css)`)
      for (const sel of selectors(body)) {
        if (/:global\b/.test(sel)) found.push(`${file}: rule "${sel}" escapes the module with :global`)
        else if (/(^|[\s,>+~])(html|body|:root|\*)([\s,>+~:.[]|$)/.test(sel)) {
          found.push(`${file}: rule "${sel}" targets an element outside the module's own root`)
        }
      }
      if (COLOUR.test(code(body))) found.push(`${file}: a colour is written literally; take it from a theme token`)
      COLOUR.lastIndex = 0
      for (const what of privateProperties(body, true)) found.push(`${file}: ${what}`)
      continue
    }
    if (!isSource(file)) continue
    for (const spec of sideEffectImports(body)) {
      if (SIDE_EFFECT_STYLE.test(spec)) found.push(`${file}: imports a stylesheet for its side effect (${spec})`)
    }
    if (COLOUR.test(code(body))) found.push(`${file}: a colour is written literally; take it from a theme token`)
    COLOUR.lastIndex = 0
    for (const what of privateProperties(body, false)) found.push(`${file}: ${what}`)
  }
  return found.sort((a, b) => a.localeCompare(b))
}

const ROUTER_MAKERS = /\b(createBrowserRouter|createMemoryRouter|createHashRouter|BrowserRouter|MemoryRouter|HashRouter|RouterProvider|unstable_HistoryRouter|HistoryRouter)\b/
const ADDRESS_BAR = /\b(?:window\.)?history\.(?:pushState|replaceState)\b|\b(?:window\.|document\.)?location\.(?:assign|replace|href\s*=[^=])/
const MANIFEST_FIELDS = ['id', 'routes', 'nav', 'permissions', 'sdk', 'load']

/**
 * RULE D: routes, navigation and permissions are the manifest's, and the shell
 * owns the router. `files` is the module's src.
 */
export function ruleD(id, files) {
  const found = []
  const manifest = files['manifest.ts'] ?? files['manifest.tsx']
  if (manifest === undefined) {
    found.push('manifest.ts: the module has no manifest')
  } else {
    const body = code(manifest)
    if (!/export\s+default\b/.test(body)) found.push('manifest.ts: the manifest is not the default export')
    for (const f of MANIFEST_FIELDS) {
      if (!new RegExp(`\\b${f}\\s*[:,(]|\\b${f}\\s*\\}`).test(body)) found.push(`manifest.ts: the manifest declares no "${f}"`)
    }
    const idm = /\bid\s*:\s*['"]([^'"]+)['"]/.exec(body)
    if (idm && idm[1] !== id) found.push(`manifest.ts: the manifest id is "${idm[1]}" but the module is "${id}"`)
    if (/\bload\s*:/.test(body) && !/\bimport\s*\(/.test(body)) found.push('manifest.ts: load does not return a dynamic import, so the module would not be a separate chunk')
  }
  for (const [file, body] of Object.entries(files)) {
    if (!isSource(file)) continue
    const text = code(body)
    const spec = specifiers(body).some((s) => /^react-router(-dom)?$/.test(s))
    if (spec && ROUTER_MAKERS.test(text)) found.push(`${file}: creates a router; the shell owns the router`)
    if (ADDRESS_BAR.test(text)) found.push(`${file}: changes the address bar outside its mounted routes`)
  }
  return found.sort((a, b) => a.localeCompare(b))
}

const STORE_PACKAGES = /^(zustand|redux|@reduxjs\/toolkit|jotai|valtio|mobx|mobx-react|recoil|nanostores)(\/|$)/
const OWN_CONNECTION = /\bnew\s+(EventSource|WebSocket)\b|\bXMLHttpRequest\b|\bnavigator\.sendBeacon\b|(?<![\w.])fetch\s*\(|\bnew\s+QueryClient\b|\bQueryClientProvider\b/
const SESSION_READ = /\bdocument\.cookie\b/

/**
 * RULE E: state and data go through the SDK — no store of its own, no connection
 * of its own, no private read of the session.
 */
export function ruleE(files) {
  const found = []
  for (const [file, body] of Object.entries(files)) {
    if (!isSource(file)) continue
    for (const spec of specifiers(body)) {
      const p = packageOf(spec)
      if (p && STORE_PACKAGES.test(p)) found.push(`${file}: keeps a store of its own (${spec})`)
      if (p && /^(axios|ky|got|isomorphic-fetch|cross-fetch|eventsource|ws|socket\.io-client)$/.test(p)) {
        found.push(`${file}: opens its own connection to the console backend (${spec})`)
      }
    }
    const text = code(body)
    const m = OWN_CONNECTION.exec(text)
    if (m) found.push(`${file}: opens its own connection or query client (${m[0].trim()}); data and live updates come from the SDK`)
    if (SESSION_READ.test(text)) found.push(`${file}: reads the session itself (document.cookie); use the SDK's session`)
  }
  return found.sort((a, b) => a.localeCompare(b))
}

export const RULES = ['a', 'b', 'c', 'd', 'e']

/** All five rules for one module: `[{ rule, message }]`. */
export function moduleRuleViolations(id, pkg, files) {
  return [
    ...ruleA(id, pkg, files).map((message) => ({ rule: 'a', message })),
    ...ruleB(id, files).map((message) => ({ rule: 'b', message })),
    ...ruleC(files).map((message) => ({ rule: 'c', message })),
    ...ruleD(id, files).map((message) => ({ rule: 'd', message })),
    ...ruleE(files).map((message) => ({ rule: 'e', message })),
  ]
}
