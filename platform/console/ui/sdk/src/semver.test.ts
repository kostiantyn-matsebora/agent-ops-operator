import { describe, expect, it } from 'vitest'
import { parseVersion, satisfies } from './semver'

describe('satisfies', () => {
  it('reads caret, tilde, comparison and exact ranges', () => {
    expect(satisfies('1.4.0', '^1.0.0')).toBe(true)
    expect(satisfies('2.0.0', '^1.0.0')).toBe(false)
    expect(satisfies('1.4.0', '^2.0.0')).toBe(false)
    expect(satisfies('0.3.5', '^0.3.1')).toBe(true)
    expect(satisfies('0.4.0', '^0.3.1')).toBe(false)
    expect(satisfies('0.0.3', '^0.0.3')).toBe(true)
    expect(satisfies('0.0.4', '^0.0.3')).toBe(false)
    expect(satisfies('1.2.9', '~1.2.3')).toBe(true)
    expect(satisfies('1.3.0', '~1.2.3')).toBe(false)
    expect(satisfies('1.2.3', '1.2.3')).toBe(true)
    expect(satisfies('1.2.4', '=1.2.3')).toBe(false)
    expect(satisfies('1.5.0', '>=1.2.0 <2.0.0')).toBe(true)
    expect(satisfies('2.0.0', '>=1.2.0 <2.0.0')).toBe(false)
    expect(satisfies('1.2.0', '>1.2.0')).toBe(false)
    expect(satisfies('1.2.0', '<=1.2.0')).toBe(true)
    expect(satisfies('9.9.9', '*')).toBe(true)
  })

  it('refuses what it cannot read rather than waving it through', () => {
    expect(satisfies('1.0.0', '^banana')).toBe(false)
    expect(satisfies('1.0', '^1.0.0')).toBe(false)
    expect(parseVersion('x')).toBeUndefined()
  })
})
