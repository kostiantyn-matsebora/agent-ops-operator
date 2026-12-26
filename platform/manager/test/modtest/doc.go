// Package modtest is the module start harness (manager-modulith design D8, D11):
// it composes ONE module the way cmd/manager does — a command processor and a
// query processor over the in-memory bus, the module's own collections handed
// in, its entry run — and nothing else.
//
// A module's start test builds a Host, composes the module under its name,
// and drives it through Send and Ask. It never builds a transport, a pool or
// a registry by hand, and it never opens Kubernetes or NATS: state is a
// MemoryCollection, so the module's rules run with no cluster.
//
// A call to a module that is not composed is REFUSED with the kernel's
// vocabulary (kernel.Absent), never a panic and never a nil result, which is
// what a handler's isolation test depends on: reaching a module you did not
// compose must fail loudly.
//
// The package sits under test/, the one layer nothing production imports
// (layering.json, "harness").
package modtest
