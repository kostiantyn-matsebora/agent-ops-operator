import { describe, expect, it } from 'vitest'
import { TOKEN_NAMES, token, tokenVar } from './tokens'
import { SDK_VERSION } from './version'
import { parseVersion } from './semver'

describe('tokens', () => {
  it('names a token as its custom property and as a var() reference', () => {
    expect(tokenVar('danger')).toBe('--ao-danger')
    expect(token('text-subtle')).toBe('var(--ao-text-subtle)')
    expect(new Set(TOKEN_NAMES).size).toBe(TOKEN_NAMES.length)
  })
})

describe('the version', () => {
  it('is a plain x.y.z the handshake can compare', () => {
    expect(parseVersion(SDK_VERSION)).toBeDefined()
  })
})
