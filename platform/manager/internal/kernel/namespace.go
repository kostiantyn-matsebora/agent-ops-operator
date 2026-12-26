package kernel

// Namespaces is the pair every namespace-scoped component now carries, in
// place of one Namespace string.
//
// Control is where the control plane lives: the manager, every wiring and
// identity CR, the state store outside its conversation-scoped kinds, NATS,
// adapters, the gateway and the console.
//
// Conversations is where a runtime pod runs, what it runs as, mounts or
// resolves, and conversation-scoped state — the placement rule design.md
// decision 1 states in full.
//
// A single-namespace install is the two fields holding one equal value, and
// every caller threads BOTH rather than branching on whether they differ:
// that is the one-code-path rule this pair exists to keep.
type Namespaces struct {
	Control       string
	Conversations string
}

// Resolve builds the pair from the two values a caller already read from its
// own environment: control, and a conversations value that may be empty.
// Empty defaults to control — the default that makes a single-namespace
// install two equal strings, never a branch on whether it was set.
func Resolve(control, conversations string) Namespaces {
	if conversations == "" {
		conversations = control
	}
	return Namespaces{Control: control, Conversations: conversations}
}

// Distinct reports whether the pair names two different namespaces. It is
// for tests and diagnostics only — never to gate behaviour, which must take
// one code path whatever this answers.
func (n Namespaces) Distinct() bool {
	return n.Control != n.Conversations
}
