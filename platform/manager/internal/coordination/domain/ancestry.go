package domain

import (
	"errors"
	"fmt"
)

// maxCausedByHops bounds a causedBy walk defensively: the ordinary budgets
// already keep a live chain finite, so a walk this long means something else is
// wrong.
const maxCausedByHops = 1000

var errNotTerminated = errors.New("causedBy chain did not terminate")

// Link is one conversation as the coordination rules see it.
type Link struct {
	ID   string
	Name string
	// Caused is true when the conversation carries causedBy, whatever ParentID
	// says: an empty parent is a broken chain, not an uncaused root.
	Caused bool
	// ParentID and Entry are causedBy.Parent and causedBy.Entry.
	ParentID string
	Entry    string
	// CoordinatorRef is the Coordinator the conversation is the own root of.
	CoordinatorRef string
}

// Lookup resolves a conversation by its own ID — the one lookup every stored
// cross-reference (causedBy.Parent) resolves through. Its error is the
// caller's to interpret, so a broken chain surfaces as the store reports it.
type Lookup func(id string) (Link, error)

// Ancestry walks `causedBy` from conv up to and including the UNCAUSED root,
// returning every conversation visited in order — conv itself first, the root
// last. One traversal, two questions asked of its result: the cycle guard
// (CoordinatorChain) and the Coordinator-owner resolution (ResolveActing).
func Ancestry(conv Link, lookup Lookup) ([]Link, error) {
	chain := []Link{conv}
	cur := conv
	for range maxCausedByHops {
		if !cur.Caused {
			return chain, nil
		}
		// By ID, never by name: CausedBy.Parent names the parent's ID, so a
		// deleted parent stays deleted when a new conversation takes its name.
		parent, err := lookup(cur.ParentID)
		if err != nil {
			return nil, err
		}
		chain = append(chain, parent)
		cur = parent
	}
	return nil, fmt.Errorf("causedBy chain from %s did not terminate", conv.Name)
}

// CoordinatorChain collects the calling conversation's OWN coordinatorRef, then
// every ancestor's: the Coordinators already on the path an invoke would extend.
func CoordinatorChain(ancestry []Link) map[string]bool {
	visited := map[string]bool{}
	for _, c := range ancestry {
		if c.CoordinatorRef != "" {
			visited[c.CoordinatorRef] = true
		}
	}
	return visited
}

// Acting is what the Coordinator-owner reach class resolves a caller into:
// which Coordinator it acts for, and the name of its own ROOT — itself when it
// carries no causedBy, or the uncaused root its chain leads to. Both fields are
// empty together when the caller resolves to no Coordinator at all.
type Acting struct {
	// Name is the Coordinator this caller acts for, "" when it acts for none.
	Name string
	// RootName is the caller's own uncaused root — itself when it IS one.
	RootName string
}

// ResolveActing reads the caller's OWN coordinatorRef first. If empty it walks
// causedBy to the uncaused root and reads THAT root's. A read of existing
// fields, never a new one. ancestry is walked only when the caller is caused.
//
// runtimepod.ResolveActingCoordinator duplicates the Name half of this: a
// member's pod needs its token derived at pod-build time, before any caller has
// presented anything to authenticate.
func ResolveActing(conv Link, ancestry func() ([]Link, error)) (Acting, error) {
	if !conv.Caused {
		if conv.CoordinatorRef == "" {
			return Acting{}, nil
		}
		return Acting{Name: conv.CoordinatorRef, RootName: conv.Name}, nil
	}
	chain, err := ancestry()
	if err != nil {
		return Acting{}, err
	}
	root := chain[len(chain)-1]
	name := conv.CoordinatorRef
	if name == "" {
		name = root.CoordinatorRef
	}
	if name == "" {
		return Acting{}, nil
	}
	return Acting{Name: name, RootName: root.Name}, nil
}

// DescendsFrom walks UP from target's causedBy chain, reporting whether it
// reaches ancestorID — the "own subtree, at any depth" bound of `read`. The
// chain is walked and compared on ID throughout. parent answers (link, found,
// error); a parent that is gone ends the walk with false.
func DescendsFrom(target Link, ancestorID string, parent func(id string) (Link, bool, error)) (bool, error) {
	cur := target
	for range maxCausedByHops {
		if !cur.Caused {
			return false, nil
		}
		if cur.ParentID == ancestorID {
			return true, nil
		}
		next, found, err := parent(cur.ParentID)
		if err != nil {
			return false, err
		}
		if !found {
			return false, nil
		}
		cur = next
	}
	return false, errNotTerminated
}
