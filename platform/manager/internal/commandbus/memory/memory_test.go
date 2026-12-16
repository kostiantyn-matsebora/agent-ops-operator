package memory_test

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/conformance"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
)

// conformanceInventory is DefaultInventory with every AckWait cleared: the
// generic declaration scenarios drive every queue through Backing's own
// bus-wide lease, read back through LeaseDuration, and a per-declaration
// override under that unchanged value would desync the two. A dedicated
// test proves the override itself (TestAckWaitOverridesTheBusLease).
func conformanceInventory() []commandbus.Declaration {
	inv := commandbus.DefaultInventory()
	for i := range inv {
		inv[i].Policy.AckWait = 0
	}
	return inv
}

// openBacking adapts memory.New to conformance.Backing: *memory.Backing
// already implements Bus and Advance, so no wrapper type is needed, only
// the narrowing return type.
func openBacking() conformance.Backing {
	return memory.New(memory.WithInventory(conformanceInventory()))
}

func TestConformance(t *testing.T) {
	conformance.Run(t, openBacking)
}

func BenchmarkConformance(b *testing.B) {
	conformance.Bench(b, openBacking)
}
