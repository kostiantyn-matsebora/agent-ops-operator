package domain

// Drain awareness: get off a node BEFORE it goes down.
//
// The corruption this exists to avoid needs three things at once — the volume
// attached, its filesystem mounted read-write with dirty metadata, and the node
// going away. agent-ops controls the first two more than it looks: when the last
// consumer of a shared context volume leaves, the volume detaches and its
// filesystem unmounts cleanly.
//
// What this does NOT claim:
//
//   - It is not a substitute for a working drain. Kubernetes already refuses to
//     schedule new pods onto a cordoned node, so nothing here needs to exclude
//     one from admission — that is the scheduler's job and it already does it.
//     An ordinary eviction also unmounts cleanly on its own.
//   - It does not close the window. A storage provider picks where a shared
//     volume is SERVED independently of where runtime pods run, so the node
//     holding the mount may not be the node being drained. Claiming otherwise
//     in the docs would be worse than the gap.
//
// What it buys is PROMPTNESS: idle pods go at cordon time rather than whenever
// the drain reaches them. That matters precisely when it went wrong — a reboot
// manager configured to force-reboot on a drain TIMEOUT does not wait for the
// drain to finish, so every second of unmount earned before the deadline counts.
//
// Off by default, because seeing a cordon at all means reading nodes, and nodes
// are cluster-scoped. Every other permission this manager holds is namespaced.

// ConditionTaints are applied by Kubernetes from a node's CONDITIONS, and mean
// "this node is unwell", never "this node is being taken down deliberately".
//
// They must not be read as a drain, and the distinction is not academic. A node
// that goes NotReady for thirty seconds of network trouble grows
// node.kubernetes.io/not-ready:NoSchedule automatically. Treating that as a
// drain would release runtime pods during exactly the incident where the
// manager can least afford to act on a stale view — and during a partition,
// across many nodes at once.
//
// node.kubernetes.io/unschedulable is deliberately NOT here: that one IS the
// cordon, and it is the taint `kubectl cordon` adds alongside the flag.
func ConditionTaints() map[string]bool {
	return map[string]bool{
		"node.kubernetes.io/not-ready":           true,
		"node.kubernetes.io/unreachable":         true,
		"node.kubernetes.io/memory-pressure":     true,
		"node.kubernetes.io/disk-pressure":       true,
		"node.kubernetes.io/pid-pressure":        true,
		"node.kubernetes.io/network-unavailable": true,
		"node.kubernetes.io/out-of-service":      true,
	}
}

// The taint effects that keep a pod off or evict it.
const (
	EffectNoSchedule = "NoSchedule"
	EffectNoExecute  = "NoExecute"
)

// Taint is one node taint, as plain data.
type Taint struct {
	Key    string
	Effect string
}

// MaintenanceTaint reports whether any taint marks a node for deliberate
// maintenance: one that keeps pods off or evicts them and is not a condition
// taint.
//
// Two spellings of a drain exist, because it can arrive as either. `kubectl
// cordon` sets `spec.unschedulable` and adds a taint, but a maintenance
// controller may mark a machine for reboot with a taint alone, and reading only
// the flag would miss precisely the automated reboot this feature exists for.
// The flag is the handler's to read; this is the taint half.
//
// Condition taints are excluded: an unwell node is not a draining node.
func MaintenanceTaint(taints []Taint) bool {
	conditions := ConditionTaints()
	for _, t := range taints {
		if t.Effect != EffectNoSchedule && t.Effect != EffectNoExecute {
			continue
		}
		if conditions[t.Key] {
			continue
		}
		return true
	}
	return false
}
