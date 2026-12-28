import type { ModuleList } from '../manifest'
import type { Session } from './session'

// THE API CLIENT, for the console backend and nothing else.
//
// Every path is relative to the page's own origin and begins `/api/`. A path
// naming another origin — absolute, protocol-relative — is refused here, in the
// one function every request goes through, so a module cannot be written that
// calls anywhere else even by mistake (console-modules: "The client reaches
// only the console backend").

/** Raised for a non-2xx response, carrying the server's own explanation. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly body: Record<string, unknown> = {},
  ) {
    super(message)
  }
}

/** Whether a path is the console backend's: same origin, under /api/. */
export function isBackendPath(path: string): boolean {
  return path.startsWith('/api/') && !path.startsWith('//') && !path.includes('://')
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  if (!isBackendPath(path)) throw new Error(`the SDK client reaches only the console backend (/api/...), not ${path}`)
  const res = await fetch(path, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
    credentials: 'same-origin',
  })
  if (res.status === 204) return undefined as T
  const text = await res.text()
  const body = text ? (JSON.parse(text) as Record<string, unknown>) : {}
  if (!res.ok) {
    // The server's message is the useful one — it names the Wired=False reason,
    // the missing grant, the refused permission or the disabled module.
    // Replacing it with a generic string is how a diagnosable failure becomes
    // "something went wrong".
    throw new ApiError(res.status, (body.error as string) ?? res.statusText, body)
  }
  return body as T
}

/** The shell's own routes, outside every module's prefix. */
export const core = {
  session: () => request<Session>('/api/session'),
  login: (token: string) => request<void>('/api/login', { method: 'POST', body: JSON.stringify({ token }) }),
  logout: () => request<void>('/api/logout', { method: 'POST' }),
  modules: () => request<ModuleList>('/api/modules'),
}

/** A module's client: every call lands under `/api/<id>/`. */
export interface ModuleClient {
  get<T>(path: string): Promise<T>
  post<T>(path: string, body?: unknown): Promise<T>
  put<T>(path: string, body?: unknown): Promise<T>
  del<T>(path: string): Promise<T>
}

export function moduleClient(id: string): ModuleClient {
  const url = (path: string) => `/api/${id}/${path.replace(/^\/+/, '')}`
  const send = <T>(method: string, path: string, body?: unknown) =>
    request<T>(url(path), { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
  return {
    get: (path) => request(url(path)),
    post: (path, body) => send('POST', path, body),
    put: (path, body) => send('PUT', path, body),
    del: (path) => send('DELETE', path),
  }
}

/** Presents a console token. Resolves true when it was accepted. */
export async function signIn(token: string): Promise<boolean> {
  try {
    await core.login(token)
    return true
  } catch {
    // Deliberately no reason: an unconfigured console and a wrong token answer
    // alike, and the form says the same thing for both.
    return false
  }
}

/** Ends the session's cookie. */
export function signOut(): Promise<void> {
  return core.logout()
}
