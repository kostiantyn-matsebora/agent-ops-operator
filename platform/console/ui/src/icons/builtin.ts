/**
 * THE BUILT-IN SET — `aops:<name>`.
 *
 * Icons ship INSIDE the surface that draws them. That is the whole point of the
 * scheme: an `aops:` reference needs no network, survives an air-gapped
 * install, and cannot break because a CDN moved. It is the only form guaranteed
 * on every surface, so it is what the chart uses.
 *
 * Paths are 24x24, single-colour, drawn with `currentColor` so they inherit the
 * text they sit beside and need no per-theme variant.
 *
 * Keep this SMALL and generic. It covers the domains the charts ship; anything
 * else is a `mdi:` name or a URL, which is exactly why those forms exist.
 */
export const BUILTIN_ICONS: Record<string, string> = {
  // Kubernetes — the helm/wheel, simplified to a single path.
  kubernetes:
    'M12 2 3.5 6v8L12 22l8.5-8V6L12 2Zm0 2.2 6.5 3.06v6.1L12 19.6l-6.5-6.24v-6.1L12 4.2Z'
    + 'M12 7a5 5 0 1 0 0 10 5 5 0 0 0 0-10Zm0 2a3 3 0 1 1 0 6 3 3 0 0 1 0-6Z',
  // A magnifier — observing, reading, changing nothing.
  observe:
    'M10 2a8 8 0 1 0 4.9 14.32l5.39 5.39 1.42-1.42-5.39-5.39A8 8 0 0 0 10 2Zm0 2a6 6 0 1 1 0 12 6 6 0 0 1 0-12Z',
  // A wrench — acting, changing things.
  operate:
    'M20.7 6.3a5 5 0 0 1-6.1 6.1L6.4 20.6a2 2 0 0 1-2.8-2.8l8.2-8.2a5 5 0 0 1 6.1-6.1l-3 3 .7 2.8 2.8.7 3-3Z',
  // A bell — something is firing.
  alert:
    'M12 2a6 6 0 0 0-6 6c0 3.6-1 5.3-1.8 6.2A1 1 0 0 0 5 16h14a1 1 0 0 0 .8-1.8C19 13.3 18 11.6 18 8a6 6 0 0 0-6-6Zm0 20a3 3 0 0 0 3-3H9a3 3 0 0 0 3 3Z',
  // A house — the home lane.
  home: 'M12 3 2 12h3v9h6v-6h2v6h6v-9h3L12 3Z',
  // A speech bubble — a chat surface.
  chat:
    'M4 4h16a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H9l-5 4V6a2 2 0 0 1 2-2Z',
  // A person — somebody typed this.
  user:
    'M12 12a5 5 0 1 0 0-10 5 5 0 0 0 0 10Zm0 2c-4.4 0-8 2.2-8 5v3h16v-3c0-2.8-3.6-5-8-5Z',
  // A robot head — the agent answered.
  agent:
    'M12 2a1 1 0 0 1 1 1v2h3a4 4 0 0 1 4 4v7a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4V9a4 4 0 0 1 4-4h3V3a1 1 0 0 1 1-1Z'
    + 'M9 11a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3Zm6 0a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3Z',
  // A gear — the system speaking on its own behalf.
  system:
    'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8Zm0 2a2 2 0 1 1 0 4 2 2 0 0 1 0-4Z'
    + 'M10.9 2h2.2l.4 2.2 1.7.7 1.8-1.3 1.5 1.5-1.3 1.8.7 1.7 2.2.4v2.2l-2.2.4-.7 1.7 1.3 1.8-1.5 1.5-1.8-1.3-1.7.7-.4 2.2h-2.2l-.4-2.2-1.7-.7-1.8 1.3-1.5-1.5 1.3-1.8-.7-1.7L2 13.1v-2.2l2.2-.4.7-1.7-1.3-1.8 1.5-1.5 1.8 1.3 1.7-.7L10.9 2Z',
  // A cube — a generic workload.
  workload:
    'M12 2 3 7v10l9 5 9-5V7l-9-5Zm0 2.3 6.5 3.6L12 11.5 5.5 7.9 12 4.3ZM5 9.6l6 3.3v6.5l-6-3.3V9.6Zm8 9.8v-6.5l6-3.3v6.5l-6 3.3Z',

  // ---- kind defaults (entity-icons) — the thirteen below, one per kind,
  // never a surface's own choice. Each is mutually distinct from the other
  // twelve and from the ten above.

  // A pipe with the flow arrow running through it — the wiring a message rides.
  pipeline: 'M2 9h20v2H2Zm0 4h20v2H2Z' + 'M9 7l7 5-7 5V7Z',
  // A fork — one root fanning out into members.
  coordinator:
    'M11 13h2v9h-2Z' + 'M6 11h12v3H6Z' + 'M6 2h2v10H6Z' + 'M11 2h2v11h-2Z' + 'M16 2h2v10h-2Z',
  // A plain badge — a capability, standalone.
  'agent-capability': 'M12 2 20 7v10l-8 5-8-5V7Z',
  // An ID card — who the agent is, not what it does.
  'agent-profile':
    'M2 5h20v1.4H2Z' + 'M2 17.6h20v1.4H2Z' + 'M2 5h1.4v14H2Z' + 'M20.6 5h1.4v14h-1.4Z'
    + 'M4.7 11A2.3 2.3 0 1 0 9.3 11A2.3 2.3 0 1 0 4.7 11Z' + 'M11 9h8v1.6h-8Z' + 'M11 12.5h8v1.6h-8Z' + 'M4 15.5h16v1.4H4Z',
  // A die with four alignment marks — what executes it.
  'agent-runtime':
    'M6 6h12v12H6Z' + 'M2 2h3v3H2Z' + 'M19 2h3v3h-3Z' + 'M2 19h3v3H2Z' + 'M19 19h3v3h-3Z',
  // A hash mark — a named channel.
  channel: 'M7 3h2.2v18H7Z' + 'M14.8 3h2.2v18h-2.2Z' + 'M2 7h20v2.2H2Z' + 'M2 14.8h20v2.2H2Z',
  // A dumbbell — bridging two sides.
  'channel-adapter': 'M2 9h6v6H2Z' + 'M16 9h6v6h-6Z' + 'M8 10.5h8v3H8Z',
  // A point throwing off rays — where a signal begins.
  'signal-source':
    'M3.5 18A2.5 2.5 0 1 0 8.5 18A2.5 2.5 0 1 0 3.5 18Z' + 'M9 15 12 11 10 16Z' + 'M13 11 17 6 14 13Z' + 'M17 7 21 2 18 9Z',
  // A funnel into a spout — adapting a signal into the system.
  'signal-adapter': 'M2 4h20l-8 10h-4Z' + 'M10 14h4v8h-4Z',
  // Strength bars — a signal in hand.
  signal: 'M3 14h3v6H3Z' + 'M8 9h3v11H8Z' + 'M13 5h3v15h-3Z' + 'M18 10h3v10h-3Z',
  // A speech bubble with an ongoing exchange inside it.
  conversation:
    'M3 4h18v1.6H3Z' + 'M3 14.4h18v1.6H3Z' + 'M3 4h1.6v12H3Z' + 'M19.4 4h1.6v12h-1.6Z' + 'M5 16h4l-3 5Z'
    + 'M6.7 10A1.3 1.3 0 1 0 9.3 10A1.3 1.3 0 1 0 6.7 10Z' + 'M10.7 10A1.3 1.3 0 1 0 13.3 10A1.3 1.3 0 1 0 10.7 10Z'
    + 'M14.7 10A1.3 1.3 0 1 0 17.3 10A1.3 1.3 0 1 0 14.7 10Z',
  // A screwdriver — the tools a capability may call.
  'mcp-toolset': 'M8 2h8l-3 4h-2Z' + 'M11 6h2v10h-2Z' + 'M9 16h6v6H9Z',
  // A plug — the servers an agent connects to.
  'mcp-config': 'M8 10h8v10H8Z' + 'M10 4h1.6v6H10Z' + 'M13 4h1.6v6h-1.6Z' + 'M11 20h2v3h-2Z',

  // ---- generic, for chart-rendered objects (entity-icons) — no kind owns
  // these, so a rendered Channel, SignalSource or toolset may declare one.

  // A clock face — the reaper's own cadence.
  schedule:
    'M4 13A8 8 0 1 0 20 13A8 8 0 1 0 4 13Z' + 'M6 13A6 6 0 1 1 18 13A6 6 0 1 1 6 13Z'
    + 'M11.3 8h1.4v5h-1.4Z' + 'M12 12.3h5v1.4h-5Z',
  // A hook — an inbound call waiting to be caught.
  webhook: 'M9 3h3v10H9Z' + 'M9 13h9v3H9Z' + 'M15 13h3v6h-3Z',
  // An open calendar with one date marked.
  events:
    'M3 6h18v1.6H3Z' + 'M3 18.4h18v1.6H3Z' + 'M3 6h1.6v14H3Z' + 'M19.4 6h1.6v14h-1.6Z'
    + 'M6 2h2v6H6Z' + 'M16 2h2v6h-2Z' + 'M8.2 13A1.8 1.8 0 1 0 11.8 13A1.8 1.8 0 1 0 8.2 13Z',
  // A paper dart — a message on its way out.
  send: 'M3 12 21 4 13 12 21 20Z',
  // A bolt — a live pulse.
  pulse: 'M13 2 5 14h6l-2 8 10-12h-6Z',
  // A square-lens magnifier — finding one thing, not watching everything.
  search:
    'M3 3h12v2H3Z' + 'M3 13h12v2H3Z' + 'M3 3h2v12H3Z' + 'M13 3h2v12h-2Z' + 'M15 15 17 13 22 18 20 20Z',
  // A prompt frame with its chevron and cursor.
  terminal:
    'M2 4h20v1.6H2Z' + 'M2 18.4h20v1.6H2Z' + 'M2 4h1.6v16H2Z' + 'M20.4 4h1.6v16h-1.6Z'
    + 'M6 9l4 4-4 4V9Z' + 'M12 15h6v1.6h-6Z',
  // An open toolbox — any other toolset's catch-all.
  tools:
    'M2 10h20v1.6H2Z' + 'M2 18.4h20v1.6H2Z' + 'M2 10h1.6v10H2Z' + 'M20.4 10h1.6v10h-1.6Z'
    + 'M9 5h6v2H9Z' + 'M9 5h2v5H9Z' + 'M13 5h2v5h-2Z' + 'M10.4 15A1.6 1.6 0 1 0 13.6 15A1.6 1.6 0 1 0 10.4 15Z',
}
