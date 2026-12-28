import { GraphView, type GraphProps } from '../GraphView'
import { workspaceChrome } from './chrome'

/** One conversation's graph, drawn in the workspace look: the topology page's canvas and chrome, opened on a replay. */
export function ConversationGraph(props: Readonly<GraphProps>) {
  return <GraphView chrome={workspaceChrome} {...props} />
}
