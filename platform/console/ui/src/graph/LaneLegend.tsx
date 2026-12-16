import { LANE_COLOR, LANE_LABEL, lanePath, type Lane } from './lane'

const LANES: Lane[] = ['signal', 'channel', 'agent']

/** What each colour and shape on the graph carries. */
export function LaneLegend() {
  return (
    <ul className="lane-legend" data-testid="lane-legend" aria-label="Traffic kinds"
      style={{ display: 'flex', gap: 14, listStyle: 'none', margin: '8px 0 0', padding: 0, fontSize: 12 }}>
      {LANES.map((l) => (
        <li key={l} data-lane={l} style={{ display: 'flex', alignItems: 'center', gap: 5 }}>
          <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
            <path d={lanePath(l, 7, 7, 4.2)} fill={LANE_COLOR[l]} />
          </svg>
          {LANE_LABEL[l]}
        </li>
      ))}
    </ul>
  )
}
