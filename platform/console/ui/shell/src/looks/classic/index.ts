import type { LookModule } from '../registry'
import { App } from './App'

// The classic look: the console's original PatternFly chrome. It no longer draws
// pages of its own — it mounts the routes the modules' manifests declare, so a
// module's page is the same in both looks. Removed by the workspace-only change
// (console-modular-architecture, section 10).

export const Shell: LookModule['Shell'] = App
