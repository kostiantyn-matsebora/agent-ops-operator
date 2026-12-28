package contract

// Activity is how many conversations one route has opened: Active are in
// flight right now, Recent is every attributed conversation still present.
type Activity struct {
	Active int
	Recent int
}

// Counts is what the conversations module tells another module about the
// conversations it owns, as counts and names only. The topology reads the
// badges of its route nodes through it.
type Counts interface {
	// RouteActivity counts conversations per route node, keyed "<kind>/<name>"
	// with kind "pipelines" or "coordinators": a conversation counts toward the
	// Pipeline that opened it, or toward the Coordinator it was caused by,
	// directly or through a member.
	RouteActivity() map[string]Activity
	// UnjoinedPipelines lists the pipelines whose channels do not include
	// consoleChannel, sorted. Empty when consoleChannel is empty.
	UnjoinedPipelines(consoleChannel string) []string
}
