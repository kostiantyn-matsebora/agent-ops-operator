package memory_test

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/conformance"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
)

// conformanceInventory is the shipped inventory the generic declaration
// scenarios run against.
func conformanceInventory() []commandbus.Declaration {
	return commandbus.DefaultInventory()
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
