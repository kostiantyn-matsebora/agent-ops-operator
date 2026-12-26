package conformance

// The one Fixture per field of state.Stores (design D-1 of
// state-store-generic-contract): written once here, reused by every backend
// that calls RunStores. Every Fixture's Edit/Marker pair carries an int
// marker through whichever field the kind actually allows Update to touch
// (store.go: publication fields are fixed at Create, only status-shaped
// fields move), so the generic engines in collection.go/expiring.go/
// appended.go never name a concrete field themselves.

import (
	"sort"
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// FixtureSourceName and FixtureChannelName are the one SignalSource and one
// Channel every Cooldowns, Receipts and AdapterState scenario below reads or
// writes through — a Part-based kind's Create needs the owning object to
// already exist (store.go's Collection on a kind whose Decl carries no
// index of its own). A backend wiring RunStores (kube's own test file)
// pre-creates both, fresh, every time its open() is called, so reusing
// these same two names across every leaf scenario is safe: each leaf's
// open() is its own fresh, empty, isolated instance.
const (
	FixtureSourceName  = "conf-source-a"
	FixtureChannelName = "conf-channel-a"
)

func intMarker(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// conversationFixture drives Run over Stores.Conversations.
var conversationFixture = Fixture[state.ConversationRecord]{
	New: func() state.ConversationRecord {
		return state.ConversationRecord{ProfileRef: profileDefault, Phase: "Working"}
	},
	Edit: func(rec state.ConversationRecord, marker int) state.ConversationRecord {
		rec.Title = strconv.Itoa(marker)
		return rec
	},
	Marker: func(rec state.ConversationRecord) int { return intMarker(rec.Title) },
	Key:    func(label string) state.Key { return state.Key("conv-" + label) },
	KeyOf:  func(rec state.ConversationRecord) state.Key { return state.Key(rec.Name) },

	Indexed: conversationIndexPool(),

	Hold: &HoldFixture[state.ConversationRecord]{
		Hold: func(rec state.ConversationRecord) state.ConversationRecord {
			rec.Finalizers = []string{"example.com/hold-a"}
			return rec
		},
		AddSecond: func(rec state.ConversationRecord) state.ConversationRecord {
			rec.Finalizers = append(append([]string{}, rec.Finalizers...), "example.com/hold-b")
			return rec
		},
		Release: func(rec state.ConversationRecord) state.ConversationRecord {
			rec.Finalizers = nil
			return rec
		},
		NumFinalizers: func(rec state.ConversationRecord) int { return len(rec.Finalizers) },
		Marked:        func(rec state.ConversationRecord) bool { return rec.DeletionRequestedAt != nil },
	},
	Identity: &IdentityFixture[state.ConversationRecord]{
		ID:        func(rec state.ConversationRecord) string { return rec.ID },
		CreatedAt: func(rec state.ConversationRecord) time.Time { return rec.CreatedAt },
		Forge: func(rec state.ConversationRecord) state.ConversationRecord {
			fake := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
			rec.ID, rec.CreatedAt, rec.DeletionRequestedAt = "caller-chosen", fake, &fake
			return rec
		},
	},
}

// conversationIndexPool builds a pool of records partitioning every one of
// state.StoreDeclarations.Conversations.Indexes into at least one matching
// and one excluded record: conversationFixture.Key is composed into each so
// it reads exactly like every other scenario's keys.
func conversationIndexPool() []Keyed[state.ConversationRecord] {
	key := func(label string) state.Key { return state.Key("conv-idx-" + label) }
	rec := func(convID, pipeline, phase, nameBase string, causedBy *state.Provenance) state.ConversationRecord {
		return state.ConversationRecord{
			ProfileRef: profileDefault, CorrelationID: convID, PipelineRef: pipeline,
			Phase: phase, NameBase: nameBase, CausedBy: causedBy,
		}
	}
	a := key("a")
	return []Keyed[state.ConversationRecord]{
		{Key: a, Record: rec("id-match", "pipe-1", "Working", "base-x", nil)},
		{Key: key("b"), Record: rec("id-other", "pipe-1", "Idle", "base-x", &state.Provenance{Parent: string(a), Entry: "e"})},
		{Key: key("c"), Record: rec("id-match", "pipe-2", "Working", "base-y", &state.Provenance{Parent: string(a), Entry: "e"})},
		{Key: key("d"), Record: rec("id-other2", "pipe-2", "Idle", "base-y", nil)},
	}
}

// runFixture drives RunAppended over Stores.Runs. Edit's marker is the name
// of one channel Grow marks delivered, except the two reserved names below,
// which flip the booleans mergeRunEdit also only ever grows — so Effects
// proves idempotence and commutativity exactly the way stores.go's
// mergeRunEdit actually merges: booleans that only turn true, a set that
// only grows, first-appearance order (compared here as a set, per
// StoreDeclarations' own comment).
var runFixture = AppendedFixture[state.ConversationRecord, state.Run]{
	NewParent: func() state.ConversationRecord { return state.ConversationRecord{ProfileRef: profileDefault} },
	NewItem:   func(id string) state.Run { return state.Run{RunID: id, Status: "succeeded"} },
	Edit: func(marker string) state.Run {
		switch marker {
		case "tracked":
			return state.Run{DeliveryTracked: true}
		case "routed":
			return state.Run{RoutedToParent: true}
		default:
			return state.Run{Delivered: []string{marker}}
		}
	},
	Effects: func(item state.Run) []string {
		var out []string
		if item.DeliveryTracked {
			out = append(out, "tracked")
		}
		if item.RoutedToParent {
			out = append(out, "routed")
		}
		out = append(out, item.Delivered...)
		sort.Strings(out)
		return out
	},
	AllIndex: state.ByAll,
	AllValue: "",
	KeyOf:    func(rec state.ConversationRecord) state.Key { return state.Key(rec.Name) },
	// A close touches the record alone: no run is appended.
	EditParent:    func(rec *state.ConversationRecord) { rec.Phase = state.PhaseClosed },
	ParentChanged: func(rec state.ConversationRecord) bool { return rec.Phase == state.PhaseClosed },
	HistoryLimit:  state.RunHistoryLimit,
	ParentIndex:   state.ByPhase,
	IndexBefore:   "",
	IndexAfter:    state.PhaseClosed,
}

// adapterStateFixture drives Run over Stores.AdapterState: the record IS the
// plain string a caller stores, so Edit ignores the old value — "the last
// write wins" (stores.go).
var adapterStateFixture = Fixture[string]{
	New:    func() string { return "0" },
	Edit:   func(_ string, marker int) string { return strconv.Itoa(marker) },
	Marker: intMarker,
	Key: func(label string) state.Key {
		return state.AdapterStateKey(state.SurfaceChannel, FixtureChannelName, label)
	},
}
