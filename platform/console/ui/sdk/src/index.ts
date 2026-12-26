// THE CONSOLE SDK — the one dependency a module's UI component has on the
// console (console-modules, rule b). It imports no module, no look and no shell.
// A change that removes or alters an export here is a MAJOR version.

export { SDK_VERSION } from './version'
export { parseVersion, satisfies } from './semver'

export { defineManifest } from './manifest'
export type {
  Manifest, ManifestNav, ManifestRoute, ModuleInfo, ModuleList, ModulePages, Permission,
} from './manifest'

export { ApiError, core, isBackendPath, moduleClient, request, signIn, signOut } from './api/client'
export type { ModuleClient } from './api/client'
export { SESSION_QUERY_KEY, useModuleList, useSession } from './api/hooks'
export type { Session } from './api/session'

export { STREAM_URL, isConnected, onConnectionChange, subscribe, useLiveConnection } from './live'

export { TOKEN_GROUPS, TOKEN_NAMES, token, tokenVar } from './tokens'
export type { TokenName } from './tokens'

export { applyTheme, resolve, startThemeSync, systemTheme, useTheme, useThemeStore } from './theme/useTheme'
export type { ResolvedTheme, ThemeChoice } from './theme/useTheme'

export { LOOK_STORAGE_KEY, applyLook, lookFromQuery, resolveLook, startLookFromUrl, useLookStore } from './theme/useLook'
export type { LookInputs, LookResolution, LookSource } from './theme/useLook'
export { LookContext, useLookContext } from './look'
export type { LookContextValue, LookInfo } from './look'

export { BUILD_DEFAULT_THEME, DEFAULT_THEME, THEMES, createThemeRegistry, defineTheme, themeCss } from './theme/themes'
export type { Scheme, Theme, TokenValues } from './theme/themes'
export {
  THEME_STORAGE_KEY, applyPalette, resolvePalette, startThemeFromUrl, themeFromQuery, usePaletteStore,
} from './theme/usePalette'
export type { PaletteInputs, PaletteResolution, PaletteSource } from './theme/usePalette'

export { PaletteContext, usePaletteContext } from './palette'
export type { PaletteContextValue } from './palette'
