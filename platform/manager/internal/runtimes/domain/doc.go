// Package domain holds the runtimes module's pure rules (manager-modulith design
// D3): which claim a volume resolves to, whether a conversation on a backend can
// carry context, how a stuck pod is classified, whether a node is being drained,
// what an egress-mediated conversation actually has enforced, and whether a
// resolved repository list is consistent.
//
// It takes and returns plain data. It imports no Kubernetes type, no CRD type and
// no state backend: a handler reads the object and maps it onto the plain facts
// a rule here takes, which is what lets every rule be tested without a cluster.
package domain
