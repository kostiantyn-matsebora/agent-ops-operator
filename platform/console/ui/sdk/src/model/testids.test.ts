import { describe, expect, it } from 'vitest'
import { ANY_MEMBER_INVOCATION, ANY_ROW, TESTID, testid } from './testids'

// The stable test identifiers are a contract: unique, and the only way an
// end-to-end spec selects (console-looks: "A selector a spec relies on SHALL
// be a stable test identifier supplied by the model layer's contract, not a
// class or a component name").

describe('the identifiers', () => {
  it('are unique', () => {
    const values = Object.values(TESTID)
    expect(new Set(values).size).toBe(values.length)
  })

  it('a keyed identifier never collides with a fixed one', () => {
    const keyed = Object.values(testid).map((f) => f('x'))
    for (const k of keyed) expect(Object.values(TESTID)).not.toContain(k)
    expect(new Set(keyed).size).toBe(keyed.length)
  })

  it('the patterns match only what they name', () => {
    expect(ANY_ROW.test(testid.row('a'))).toBe(true)
    for (const fixed of Object.values(TESTID)) expect(ANY_ROW.test(fixed)).toBe(false)
    expect(ANY_MEMBER_INVOCATION.test(testid.memberInvocation('a'))).toBe(true)
    expect(ANY_MEMBER_INVOCATION.test(TESTID.memberInvocationToggle)).toBe(false)
  })
})
