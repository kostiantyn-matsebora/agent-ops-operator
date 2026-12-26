package domain

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"

// Node is one conversation of a subtree as BuildTree nests it: its own ID, the
// ID of the parent it was caused by, and its projection.
type Node struct {
	ID         string
	ParentID   string
	Projection contract.Projection
}

// BuildTree nests a flat descendant list under root by parent ID. The list is
// walked once into a parent-to-children index rather than searched per node, so
// the cost is linear in the subtree's size.
func BuildTree(root Node, descendants []Node) *contract.TreeNode {
	byParent := map[string][]Node{}
	for i := range descendants {
		byParent[descendants[i].ParentID] = append(byParent[descendants[i].ParentID], descendants[i])
	}
	var build func(n Node) *contract.TreeNode
	build = func(n Node) *contract.TreeNode {
		out := &contract.TreeNode{Projection: n.Projection}
		children := byParent[n.ID]
		for i := range children {
			out.Members = append(out.Members, build(children[i]))
		}
		return out
	}
	return build(root)
}

// Path is the set of Coordinator names already on the path a static readiness
// check has walked.
type Path map[string]bool

// NewPath starts a path at one Coordinator.
func NewPath(name string) Path { return Path{name: true} }

// Contains reports whether name is already on the path: a `coordinatorRef`
// naming one is a STATIC cycle, reported as a problem rather than recursed
// into, since that recursion would never terminate. The static counterpart to
// the live, causedBy-walking guard `invoke` runs.
func (p Path) Contains(name string) bool { return p[name] }

// With is a copy of the path extended by name; the original is untouched, so
// sibling entries never see each other's descent.
func (p Path) With(name string) Path {
	next := make(Path, len(p)+1)
	for k := range p {
		next[k] = true
	}
	next[name] = true
	return next
}
