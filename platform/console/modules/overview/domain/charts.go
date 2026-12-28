package domain

import (
	"sort"
	"time"
)

// historicalCharts are the queries the console offers, over its OWN metric set.
// Each is an aggregate by construction — the cardinality rule keeps ids out of
// labels, so nothing here can identify a specific conversation, and the UI
// labels these views "aggregate" for that reason.
var historicalCharts = map[string]string{ //nolint:gochecknoglobals // read-only closed inventory
	"throughput":      `sum by (pipeline) (rate(agentops_conversations_created_total[5m]) * 60)`,
	"runDurationP95":  `histogram_quantile(0.95, sum by (le, pipeline) (rate(agentops_run_duration_seconds_bucket[5m])))`,
	"runDurationP50":  `histogram_quantile(0.50, sum by (le, pipeline) (rate(agentops_run_duration_seconds_bucket[5m])))`,
	"queueDepth":      `sum by (adapter) (agentops_channel_ops_queued)`,
	"claimedDepth":    `sum by (adapter) (agentops_channel_ops_claimed)`,
	"runtimeSlots":    `agentops_runtime_slots_in_use`,
	"runtimeSlotsMax": `agentops_runtime_slots_max`,
	"signalsDropped":  `sum by (source, reason) (rate(agentops_signals_dropped_total[5m]) * 60)`,
}

// minStep is the finest resolution asked of a metrics backend.
const minStep = 15 * time.Second

// targetPoints is how many points a chart is asked for: enough to draw, few
// enough that a week-long window is not a denial-of-service on the backend.
const targetPoints = 200

// ChartQuery returns the query behind a named chart.
func ChartQuery(name string) (string, bool) {
	q, ok := historicalCharts[name]
	return q, ok
}

// ChartNames lists the charts the console offers, sorted.
func ChartNames() []string {
	names := make([]string, 0, len(historicalCharts))
	for name := range historicalCharts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// StepFor picks a resolution giving roughly 200 points, never finer than 15s and
// always a clean multiple of it.
func StepFor(window time.Duration) time.Duration {
	step := window / targetPoints
	if step < minStep {
		return minStep
	}
	return step.Round(minStep)
}
