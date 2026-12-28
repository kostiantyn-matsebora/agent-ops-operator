// The one piece of semver the manifest handshake needs: does a version satisfy
// a range. Written here, not taken from the `semver` package, because the
// grammar a manifest may use is small and closed — and a dependency in the SDK
// is a dependency in every module.
//
// Grammar: whitespace-separated comparators, ALL of which must hold.
//   ^1.2.3  >=1.2.3 <2.0.0   compatible with 1.2.3 (same major; for 0.x the same minor)
//   ~1.2.3                    same major.minor, patch at least 3
//   >=  >  <=  <  =  1.2.3    the comparison, or equality
//   *  or empty               anything

export type Triple = readonly [number, number, number]

const VERSION = /^(\d+)\.(\d+)\.(\d+)$/

export function parseVersion(v: string): Triple | undefined {
  const m = VERSION.exec(v.trim())
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : undefined
}

function cmp(a: Triple, b: Triple): number {
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] < b[i] ? -1 : 1
  return 0
}

type Comparator = (v: Triple) => boolean

function comparator(token: string): Comparator | undefined {
  if (token === '*' || token === '') return () => true
  const m = /^(\^|~|>=|<=|>|<|=)?(\d+\.\d+\.\d+)$/.exec(token)
  if (!m) return undefined
  const base = parseVersion(m[2])!
  switch (m[1] ?? '=') {
    case '^': {
      // 0.x.y is compatible only within the same minor, 0.0.z only with itself.
      const upper: Triple = base[0] > 0 ? [base[0] + 1, 0, 0] : base[1] > 0 ? [0, base[1] + 1, 0] : [0, 0, base[2] + 1]
      return (v) => cmp(v, base) >= 0 && cmp(v, upper) < 0
    }
    case '~':
      return (v) => cmp(v, base) >= 0 && cmp(v, [base[0], base[1] + 1, 0]) < 0
    case '>=':
      return (v) => cmp(v, base) >= 0
    case '<=':
      return (v) => cmp(v, base) <= 0
    case '>':
      return (v) => cmp(v, base) > 0
    case '<':
      return (v) => cmp(v, base) < 0
    default:
      return (v) => cmp(v, base) === 0
  }
}

/**
 * Whether `version` satisfies `range`. A range this grammar cannot read, or a
 * version that is not x.y.z, satisfies NOTHING: an unreadable declaration is
 * refused by name, never waved through.
 */
export function satisfies(version: string, range: string): boolean {
  const v = parseVersion(version)
  if (!v) return false
  const parts = range.trim().split(/\s+/)
  const checks = parts.map(comparator)
  if (checks.some((c) => c === undefined)) return false
  return checks.every((c) => c!(v))
}
