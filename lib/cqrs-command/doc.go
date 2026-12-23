// Package command is the command processor of the shared CQRS library.
//
// A CommandProcessor runs a command now in the calling process (Send) or
// later through the async transport (Post). The caller chooses the mode by
// contract; registration carries the handler and the async delivery policy.
//
// The async machinery — the task model, the consumer pool, the memory
// transport, the conformance suite and the hand-over contract — is this
// module's implementation. The NATS extension lives in cqrs-command-nats.
// The shared contracts and vocabulary live in cqrs.
package command
