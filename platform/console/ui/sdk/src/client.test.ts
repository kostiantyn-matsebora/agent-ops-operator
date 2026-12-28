import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, core, isBackendPath, moduleClient, request, signIn, signOut } from './api/client'

const fetchMock = vi.fn()
vi.stubGlobal('fetch', fetchMock)

afterEach(() => fetchMock.mockReset())

const reply = (status: number, body?: unknown) =>
  Promise.resolve(new Response(body === undefined ? null : JSON.stringify(body), { status }))

describe('the client reaches only the console backend', () => {
  it('accepts a same-origin /api/ path and refuses every other origin', () => {
    expect(isBackendPath('/api/session')).toBe(true)
    expect(isBackendPath('https://example.test/api/x')).toBe(false)
    expect(isBackendPath('//example.test/api/x')).toBe(false)
    expect(isBackendPath('/elsewhere')).toBe(false)
    expect(isBackendPath('api/session')).toBe(false)
  })

  it('throws before any request leaves for another origin', async () => {
    await expect(request('https://example.test/api/x')).rejects.toThrow(/only the console backend/)
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe('request', () => {
  it('sends the cookie and parses the body', async () => {
    fetchMock.mockReturnValueOnce(reply(200, { ok: true }))
    expect(await request('/api/x')).toEqual({ ok: true })
    expect(fetchMock.mock.calls[0][1]).toMatchObject({ credentials: 'same-origin' })
  })

  it('answers undefined to 204 and carries the server’s own message on a refusal', async () => {
    fetchMock.mockReturnValueOnce(reply(204))
    expect(await request('/api/x')).toBeUndefined()
    fetchMock.mockReturnValueOnce(reply(403, { error: 'permission write required', permission: 'write' }))
    const err = await request('/api/x').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 403, message: 'permission write required', body: { permission: 'write' } })
  })
})

describe('moduleClient', () => {
  it('puts every call under /api/<id>/', async () => {
    const q = moduleClient('queues')
    fetchMock.mockImplementation(() => reply(200, {}))
    await q.get('summary')
    await q.get('/leading')
    await q.post('items', { a: 1 })
    await q.put('items/1', { a: 2 })
    await q.del('items/1')
    expect(fetchMock.mock.calls.map((c) => [c[0], c[1].method, c[1].body])).toEqual([
      ['/api/queues/summary', undefined, undefined],
      ['/api/queues/leading', undefined, undefined],
      ['/api/queues/items', 'POST', '{"a":1}'],
      ['/api/queues/items/1', 'PUT', '{"a":2}'],
      ['/api/queues/items/1', 'DELETE', undefined],
    ])
  })
})

describe('the core routes and the session verbs', () => {
  it('reads the session and the module list from the shell’s own routes', async () => {
    fetchMock.mockImplementation(() => reply(200, {}))
    await core.session()
    await core.modules()
    expect(fetchMock.mock.calls.map((c) => c[0])).toEqual(['/api/session', '/api/modules'])
  })

  it('signs in saying only whether the token was accepted, and signs out', async () => {
    fetchMock.mockReturnValueOnce(reply(204)).mockReturnValueOnce(reply(401, { error: 'no' })).mockReturnValueOnce(reply(204))
    expect(await signIn('good')).toBe(true)
    expect(await signIn('bad')).toBe(false)
    await signOut()
    expect(fetchMock.mock.calls[2][0]).toBe('/api/logout')
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ token: 'good' })
  })
})
