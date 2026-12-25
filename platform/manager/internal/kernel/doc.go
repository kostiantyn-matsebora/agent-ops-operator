// Package kernel is the small vocabulary every layer of the manager shares
// (manager-modulith design D7): identifiers, the control/conversations
// Namespaces pair, and the closed error vocabulary a refusal speaks.
//
// It imports only the standard library and the command/query library's core
// (lib/cqrs), so any layer may import it and it can import nothing of the
// manager. A type enters it only when three modules need it. A CRD type never
// does: api/v1alpha1 stays at the edge, read by a trigger or a store.
package kernel
