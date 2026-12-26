// Per-class mark: an outline and a glyph, drawn at the origin.
//
// Kiali gives each element class its own silhouette so a graph is readable
// before any label is. The outlines are sized for a mark scaled by MARK_SCALE,
// and the glyphs sit inside them on the same origin — one path each, so a node
// is a <g> of two paths and nothing fights over sizing or fill.
//
// A GLYPH NEVER TOUCHES ITS OUTLINE. Every shape states the rectangles the
// outline stays out of (CLEARANCE), every glyph stays inside one of them, and
// shapes.test.ts flattens both paths to check it. The cloud shipped with the
// globe crossing its bottom line once; the numbers are here so it cannot again.

export type ShapeKind =
  | 'hexagon' | 'plaque' | 'rect' | 'chip' | 'cloud' | 'server' | 'hub'
  | 'circle' | 'stadium' | 'diamond' | 'diamond2' | 'cylinder' | 'note' | 'box'

export const MARK_SCALE = 1.95
/** How far from a node's centre an edge stops. */
export const MARK_RADIUS = 38
export const LABEL_Y = 54
export const CAPTION_Y = 70

const SHAPES: Record<ShapeKind, string> = {
  hexagon: 'M-18 0 L-9 -15 L9 -15 L18 0 L9 15 L-9 15 Z',
  plaque: 'M-18 -12 h36 v24 h-36 z M-18 -6 h-3 M-18 6 h-3',
  rect: 'M-22 -13 h44 a3 3 0 0 1 3 3 v20 a3 3 0 0 1 -3 3 h-44 a3 3 0 0 1 -3 -3 v-20 a3 3 0 0 1 3 -3 z',
  chip: 'M-17 -11 h34 v22 h-34 z',
  cloud: 'M-18 13 a9 9 0 0 1 1 -18 a13 13 0 0 1 25 -3 a10 10 0 0 1 10 21 z',
  server: 'M-17 -14 h34 v10 h-34 z M-17 4 h34 v10 h-34 z',
  hub: 'M-26 -17 h52 a4 4 0 0 1 4 4 v26 a4 4 0 0 1 -4 4 h-52 a4 4 0 0 1 -4 -4 v-26 a4 4 0 0 1 4 -4 z',
  circle: 'M-15 0 a15 15 0 1 0 30 0 a15 15 0 1 0 -30 0',
  stadium: 'M-12 -12 h24 a12 12 0 0 1 0 24 h-24 a12 12 0 0 1 0 -24 z',
  // Grown from an original ±17 vertex (entity-icons): a diamond that size
  // only clears an axis-aligned box out to about ±8.5 at its corner, short of
  // the icon box every CRD-kind mark now needs (ICON_HALF below).
  diamond: 'M0 -20 L20 0 L0 20 L-20 0 Z',
  diamond2: 'M0 -20 L20 0 L0 20 L-20 0 Z M-20 0 h-4 M20 0 h4',
  // The rim shifted up from the original centre y=-10 (entity-icons): its
  // front edge dipped to y=-5, inside the icon box every CRD-kind mark now
  // needs. At y=-15 the dip lands at y=-10, clear of it.
  cylinder: 'M-16 -15 a16 5 0 0 0 32 0 a16 5 0 0 0 -32 0 v25 a16 5 0 0 0 32 0 v-25',
  // The folded corner shrank from 8 to 5 units (entity-icons): the crease's
  // inner vertex moved from y=-7 — inside the icon box every CRD-kind mark
  // now needs — to y=-10, clear of it.
  note: 'M-13 -15 h21 l5 5 v25 h-26 z M8 -15 v5 h5',
  box: 'M-10 -10 h20 v20 h-20 z M-10 -10 l5 -5 h20 v20 l-5 5 M10 -10 l5 -5',
}

/** Half the side of the box a declared icon is drawn in, centred on the mark: inside every shape's clearance. */
export const ICON_HALF = 9

/** [x0, y0, x1, y1] in mark units: where a shape's outline never goes, and where its glyph always is. */
export type Clearance = [number, number, number, number]

export const CLEARANCE: Record<ShapeKind, Clearance[]> = {
  // Widened to the icon box's own bound (entity-icons): the hexagon's slanted
  // edges clear an axis-aligned ±9 box with room to spare (margin holds down
  // to about x=±12.6 at y=±9).
  hexagon: [[-12, -9, 12, 9]],
  plaque: [[-16, -10, 16, 10]],
  rect: [[-22, -11, 22, 11]],
  chip: [[-15, -9, 15, 9]],
  cloud: [[-8, -7, 8, 7]],
  // Two slabs: a glyph decorates each rather than crossing the gap between them.
  server: [[-15, -12, 15, -6], [-15, 6, 15, 12]],
  hub: [[-26, -14, 26, 14]],
  circle: [[-10, -10, 10, 10]],
  stadium: [[-18, -10, 18, 10]],
  // The ±20 vertex diamond clears an axis-aligned ±9 box at every corner
  // (9+9=18 < 20).
  diamond: [[-9, -9, 9, 9]],
  diamond2: [[-9, -9, 9, 9]],
  // The rim's front edge now dips only to y=-10 (shape above): the icon box
  // clears it.
  cylinder: [[-9, -9, 9, 9]],
  // The fold's inner corner now sits at y=-10 (shape above): the icon box
  // clears it.
  note: [[-9, -9, 9, 9]],
  // The cube's front face, on the origin; the two other faces sit above and to the right.
  box: [[-9, -9, 9, 9]],
}

const GLYPHS = {
  // Shared with the CRD-kind signal/channel adapter classes, which no longer
  // carry their own glyph (`entity-icons` D-6: a CRD-kind node draws its
  // resolved icon, not a second glyph set) but are implemented by these same
  // component classes, which keep theirs.
  adapter: 'M-4 -6 v4 M4 -6 v4 M-6 -2 h12 v2 a6 6 0 0 1 -12 0 z M0 6 v3',
  pod: 'M-4 -4 h8 v8 h-8 z',
  manager: 'M-7 -5 h14 v10 h-14 z M-7 -1 h14 M-3 3 h.01 M0 3 h.01',
  image: 'M-6 -6 h12 v12 h-12 z M-2 -2 h4 v4 h-4 z M0 -9 v3 M0 6 v3 M-9 0 h3 M6 0 h3',
  model: 'M0 -5 l1.5 3.5 3.5 1.5 -3.5 1.5 -1.5 3.5 -1.5 -3.5 -3.5 -1.5 3.5 -1.5 z',
  mcpserver: 'M-7 -9 h14 M-7 9 h14',
  // A pod running an MCP server wears a small server: the slab bars above sit
  // in the server SHAPE's slabs, and on a cube's face they would hug its edges.
  server: 'M-6 -6 h12 v4 h-12 z M-6 2 h12 v4 h-12 z',
  container: 'M-6 -4 h12 M-6 0 h12 M-6 4 h12',
  gateway: 'M-7 0 h14 M3 -4 l4 4 -4 4 M-3 -4 l-4 4 4 4',
  job: 'M0 -6 a6 6 0 1 0 0.01 0 M0 -3 v3 l2 2',
  external: 'M0 -6.5 a6.5 6.5 0 1 0 0.01 0 M-6.5 0 h13 M0 -6.5 c-3.4 3.2 -3.4 9.8 0 13 M0 -6.5 c3.4 3.2 3.4 9.8 0 13',
  repository: 'M-3 -6 a2 2 0 1 0 0.01 0 M-3 6 a2 2 0 1 0 0.01 0 M5 -2 a2 2 0 1 0 0.01 0 M-3 -4 v8 M-3 0 c0 -3 8 0 8 -2',
} as const

export interface NodeStyle {
  shape: ShapeKind
  /**
   * Drawn on a grid centred at the origin, about ±9 across. A CRD-kind class
   * carries none — it draws its resolved entity icon instead, in the same box
   * (`entity-icons` D-6). Only component and infrastructure classes keep one.
   */
  glyph?: string
  label: string
}

export const NODE_STYLES: Record<string, NodeStyle> = {
  // Model — CRD kinds. Each draws its resolved icon (declared, else the
  // kind's default) through the icon box, never a glyph of its own.
  signaladapters: { shape: 'plaque', label: 'Signal adapter' },
  signalsources: { shape: 'hexagon', label: 'Signal source' },
  pipelines: { shape: 'rect', label: 'Pipeline' },
  coordinators: { shape: 'rect', label: 'Coordinator' },
  agentprofiles: { shape: 'circle', label: 'Profile' },
  agentcapabilities: { shape: 'circle', label: 'Agent capability' },
  agentruntimes: { shape: 'stadium', label: 'Runtime' },
  mcptoolsets: { shape: 'diamond', label: 'Toolset' },
  mcpconfigs: { shape: 'diamond2', label: 'MCP config' },
  channels: { shape: 'cylinder', label: 'Channel' },
  channeladapters: { shape: 'plaque', label: 'Channel adapter' },
  conversations: { shape: 'note', label: 'Conversation' },
  // Signal is a Configuration-page kind only — it carries no wiring edges of
  // its own, so it never appears as a Model/graph node, just the icon the
  // Configuration list and detail pages draw beside its name.
  signals: { shape: 'plaque', label: 'Signal' },
  // Components
  manager: { shape: 'hub', glyph: GLYPHS.manager, label: 'Manager' },
  'signal-adapter': { shape: 'plaque', glyph: GLYPHS.adapter, label: 'Signal adapter' },
  'channel-adapter': { shape: 'plaque', glyph: GLYPHS.adapter, label: 'Channel adapter' },
  gateway: { shape: 'plaque', glyph: GLYPHS.gateway, label: 'Gateway' },
  'runtime-image': { shape: 'stadium', glyph: GLYPHS.image, label: 'Runtime image' },
  sidecar: { shape: 'chip', glyph: GLYPHS.container, label: 'Sidecar' },
  housekeeping: { shape: 'box', glyph: GLYPHS.job, label: 'Housekeeping' },
  model: { shape: 'cloud', glyph: GLYPHS.model, label: 'Model' },
  'mcp-server': { shape: 'server', glyph: GLYPHS.mcpserver, label: 'MCP server' },
  repository: { shape: 'circle', glyph: GLYPHS.repository, label: 'Repository' },
  external: { shape: 'cloud', glyph: GLYPHS.external, label: 'External system' },
  workload: { shape: 'box', glyph: GLYPHS.pod, label: 'Workload' },
  // Infrastructure
  pod: { shape: 'box', glyph: GLYPHS.pod, label: 'Pod' },
  container: { shape: 'chip', glyph: GLYPHS.container, label: 'Container' },
}

/** A pod's glyph is what it runs: a pod is a pod, but each one has a purpose. */
export const ROLE_GLYPH: Record<string, string> = {
  manager: GLYPHS.manager,
  'signal-adapter': GLYPHS.adapter,
  'channel-adapter': GLYPHS.adapter,
  gateway: GLYPHS.gateway,
  'runtime-image': GLYPHS.image,
  housekeeping: GLYPHS.job,
  'mcp-server': GLYPHS.server,
}

export function styleFor(cls: string): NodeStyle {
  return NODE_STYLES[cls] ?? { shape: 'rect', glyph: GLYPHS.pod, label: cls }
}

export function shapePath(shape: ShapeKind): string {
  return SHAPES[shape]
}

export function plural(label: string): string {
  return /[^aeiou]y$/.test(label) ? `${label.slice(0, -1)}ies` : `${label}s`
}
