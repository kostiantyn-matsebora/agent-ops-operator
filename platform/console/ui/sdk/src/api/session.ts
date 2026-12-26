// The console session: authentication, identity and what the viewer may do.
// Served by `GET /api/session`; the shell and every module read it through the
// SDK (rule e), never from the cookie or a header.

export interface Session {
  authenticated: boolean
  configured: boolean
  identity: string
  /** Where `identity` came from: a proxy, the shared token, or nobody. */
  identitySource: 'forward-auth' | 'token' | ''
  /** `token` = this console authenticates; `external` = something in front does. */
  authMode: 'token' | 'external'
  /** What the release named as the thing authenticating instead. */
  externalAuthenticator: string
  writeEnabled: boolean
  /** writeEnabled AND an identity to attribute the write to. */
  canWrite: boolean
  canOriginate: boolean
  /**
   * Close/reopen/delete/reset-context and the read marks, over /command/*
   * (channel-output-only task 6.4). Distinct from canWrite — the read marks
   * need no console.write.enabled at all — but it needs an identity AND the
   * chart's commandToken to have reached this console. False renders every
   * command action unavailable rather than erroring on first use.
   */
  canCommand: boolean
  metrics: boolean
  /** The install's default look; omitted when it names no known look. */
  defaultLook?: string
  /** The install's default theme (`console.defaultTheme`); omitted when the install names none. */
  defaultTheme?: string
}
