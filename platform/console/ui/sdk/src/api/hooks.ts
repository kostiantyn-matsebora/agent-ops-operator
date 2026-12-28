import { useQuery } from '@tanstack/react-query'
import { core } from './client'

/** The session's query key: the shell's own reader shares the SDK's cache entry. */
export const SESSION_QUERY_KEY = ['session'] as const

/** The console session. Cached under one key, so every reader shares one request. */
export function useSession() {
  return useQuery({ queryKey: SESSION_QUERY_KEY, queryFn: core.session, staleTime: 30_000 })
}

/** The module list the console backend serves (`GET /api/modules`). */
export function useModuleList(enabled = true) {
  return useQuery({ queryKey: ['modules'], queryFn: core.modules, staleTime: Infinity, enabled })
}
