// Package claimants reads the wiring kinds a signal source is claimed by and a
// chat name addresses — a Pipeline or a Coordinator — as one plain Claimant,
// and resolves which Pipeline a conversation was opened through
// (manager-modulith design D6's shared-schema pattern).
//
// It is the foundation's, not the wiring module's: wiring answers who claims a
// source, conversations and runtimes both read a conversation's own
// claimant, and a module may reach another only through its contract, which
// cannot carry a CRD type. The package decides nothing about wiring; it only
// reads the CRs.
package claimants
