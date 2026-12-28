#!/usr/bin/env node
// THE STANDALONE MODULE CHECK (console-modules: "A check builds each module
// standalone and enforces the five rules").
//
// For each modules/<id>/ui it
//   1. asserts rules a to e over the component's source and package.json
//      (tools/lib/rules.mjs — the same patterns the layer-boundary test reads), and
//   2. builds the component ALONE: no shell and no other module can be reached
//      (an import resolving outside the module's own directory, the SDK and
//      node_modules fails the build), the SDK and the declared peers are
//      external — installed, not bundled — and the output is then read for any
//      shared library that ended up bundled anyway (rule a).
//
// A failure is one line — `module <id>: rule <x>: <file>: <what>` — and the
// exit status is 1. Run from the workspace root:  npm run check:modules

import { existsSync, readdirSync, readFileSync, realpathSync, statSync } from 'node:fs'
import { dirname, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import { SDK_PACKAGE, SHARED_LIBRARIES, moduleRuleViolations, packageOf } from './lib/rules.mjs'

const here = dirname(fileURLToPath(import.meta.url))
export const CONSOLE_ROOT = resolve(here, '..')

/** Every file under `dir` with one of the extensions, keyed by its path below `dir`. */
function readTree(dir, exts) {
  const files = {}
  const walk = (d) => {
    for (const name of readdirSync(d)) {
      const full = join(d, name)
      if (statSync(full).isDirectory()) {
        if (name !== 'node_modules' && name !== 'dist') walk(full)
      } else if (exts.some((e) => name.endsWith(e))) {
        files[relative(dir, full).split(sep).join('/')] = readFileSync(full, 'utf8')
      }
    }
  }
  if (existsSync(dir)) walk(dir)
  return files
}

/** Resolves nothing outside the module, the SDK and node_modules: no shell, no other module. */
function isolation(moduleDir, sdkDir, id, found) {
  const inside = (p) => p === moduleDir || p.startsWith(moduleDir + sep)
  const inSdk = (p) => p === sdkDir || p.startsWith(sdkDir + sep)
  return {
    name: 'standalone-isolation',
    // BEFORE Vite's own resolver, which would otherwise answer first and this hook would never run.
    enforce: 'pre',
    async resolveId(source, importer, options) {
      if (!importer || source.startsWith('\0')) return null
      const r = await this.resolve(source, importer, { ...options, skipSelf: true })
      if (!r || r.external) return null
      const path = realpathSync(r.id.split('?')[0])
      if (inside(path) || inSdk(path) || path.split(sep).includes('node_modules')) return null
      const file = relative(moduleDir, importer.split('?')[0]).split(sep).join('/')
      found.push({ rule: 'b', message: `${file}: the build resolves ${source} outside the module (${relative(CONSOLE_ROOT, path)}); no shell and no other module is present` })
      return null
    },
  }
}

/** The shared libraries that ended up INSIDE the output instead of staying external. */
function bundledShared(output) {
  const hits = new Set()
  for (const chunk of output) {
    if (chunk.type !== 'chunk') continue
    for (const id of Object.keys(chunk.modules)) {
      const norm = id.split(sep).join('/')
      const i = norm.lastIndexOf('node_modules/')
      if (i < 0) continue
      const parts = norm.slice(i + 'node_modules/'.length).split('/')
      const name = parts[0].startsWith('@') ? parts.slice(0, 2).join('/') : parts[0]
      if (SHARED_LIBRARIES.includes(name)) hits.add(name)
    }
  }
  return [...hits].sort((a, b) => a.localeCompare(b))
}

/**
 * Checks one module. `dir` is modules/<id>/ui. Returns [{ module, rule, message }].
 * `build: false` runs the static rules only.
 */
export async function checkModule(id, dir, { sdkDir = join(CONSOLE_ROOT, 'ui', 'sdk'), build: doBuild = true } = {}) {
  const found = []
  const pkgPath = join(dir, 'package.json')
  if (!existsSync(pkgPath)) return [{ module: id, rule: 'a', message: 'package.json: the module is not a workspace package' }]
  const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'))
  const files = readTree(join(dir, 'src'), ['.ts', '.tsx', '.css', '.scss', '.sass', '.less'])
  found.push(...moduleRuleViolations(id, pkg, files).map((v) => ({ module: id, ...v })))

  if (doBuild && existsSync(join(dir, 'src', 'manifest.ts'))) {
    const external = (spec) => {
      const p = packageOf(spec)
      return !!p && (p === SDK_PACKAGE || p in (pkg.peerDependencies ?? {}))
    }
    const during = []
    try {
      const result = await build({
        root: dir,
        configFile: false,
        logLevel: 'silent',
        esbuild: { jsx: 'automatic' },
        plugins: [isolation(realpathSync(dir), realpathSync(sdkDir), id, during)],
        build: {
          write: false,
          minify: false,
          lib: { entry: join(dir, 'src', 'manifest.ts'), formats: ['es'], fileName: 'manifest' },
          rollupOptions: { external },
        },
      })
      const output = (Array.isArray(result) ? result : [result]).flatMap((r) => r.output)
      for (const lib of bundledShared(output)) {
        found.push({ module: id, rule: 'a', message: `build output: ${lib} is bundled into the module; a shared library is a peer dependency` })
      }
    } catch (err) {
      if (during.length === 0) found.push({ module: id, rule: 'build', message: `the module does not build alone: ${String(err?.message ?? err).split('\n')[0]}` })
    }
    found.push(...during.map((v) => ({ module: id, ...v })))
  }
  return dedupe(found)
}

function dedupe(list) {
  const seen = new Set()
  return list.filter((v) => !seen.has(JSON.stringify(v)) && seen.add(JSON.stringify(v)))
}

/** The module directories under `<root>/modules/*\/ui`. */
export function discover(root = CONSOLE_ROOT) {
  const modules = join(root, 'modules')
  if (!existsSync(modules)) return []
  return readdirSync(modules)
    .filter((id) => existsSync(join(modules, id, 'ui')))
    .sort()
    .map((id) => ({ id, dir: join(modules, id, 'ui') }))
}

export function format(v) {
  return `module ${v.module}: rule ${v.rule}: ${v.message}`
}

async function main(argv) {
  const only = argv.filter((a) => !a.startsWith('-'))
  const mods = discover().filter((m) => only.length === 0 || only.includes(m.id))
  if (mods.length === 0) {
    console.log('check-modules: no module UI component found under modules/*/ui; nothing to check')
    return 0
  }
  let failed = 0
  for (const m of mods) {
    const violations = await checkModule(m.id, m.dir)
    for (const v of violations) console.error(format(v))
    console.log(`${violations.length === 0 ? 'ok  ' : 'FAIL'} module ${m.id}: standalone build and rules a-e`)
    failed += violations.length
  }
  return failed === 0 ? 0 : 1
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).then((code) => process.exit(code), (err) => {
    console.error(err)
    process.exit(2)
  })
}
