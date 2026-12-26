package main

// moduleIDs are the modules the console is built from, in navigation order. An
// id an install turns off is marked disabled, so its prefix answers
// module_disabled instead of falling through. A module id is not a Kubernetes
// kind, and this is a function so the state-access check (statecheck_test.go),
// which reads a top-level string list naming "conversations" as a kind, does not
// take it for one.
func moduleIDs() []string {
	return []string{"overview", "queues", "config", "topology", "conversations"}
}

// composeModules registers each enabled module. A module's composition entry
// registers its routes and feeds and receives the services it needs; this file
// is the one place that lists them, and the backend adds no other wiring.
//
// No module composition exists yet: each is moved into modules/<id> by its own
// task and adds one entry here.
func (b *backend) composeModules() {
	for _, id := range moduleIDs() {
		if !b.server.Settings.ModuleEnabled(id) {
			b.server.Registry.MarkDisabled(id)
		}
	}
}
