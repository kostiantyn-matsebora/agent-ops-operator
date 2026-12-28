import type { LookModule } from '../registry'
import { Shell as WorkspaceShell } from './Shell'

// The workspace look: the conversations as one workspace — a navigation
// panel, a list and a thread — filling the window, drawn with its own plain
// CSS (shared/wk.css). It supplies the chrome and the page vocabulary the
// modules' pages are drawn in, and mounts the routes their manifests declare.
// It imports the SDK, never the API client and never another look.

export const Shell: LookModule['Shell'] = WorkspaceShell
