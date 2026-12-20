// Package commandbus is the shared command and query processor library.
//
// This is the spike release (v0.0.1) proving the shared-module mechanism:
// a tag with a lib/<name>/ prefix, resolved by the Go module proxy from a
// component whose image builds from its own directory. The Bus, its
// consumer pool, backends and conformance suite move here unchanged in the
// command-query-processor-library change, and the command processor's sync
// scenario and the separate query processor join them.
package commandbus