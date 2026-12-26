package command

import (
	"strings"
	"time"
)

// Backoff is the delay a Retrying task waits out before it is claimable
// again, computed as a jittered value between Min and Max (design D-5).
// Min == Max with Jitter false is a fixed delay.
type Backoff struct {
	Min, Max time.Duration
	Jitter   bool
}

// Policy is everything a queue (or one of its kinds) declares about how it
// runs (design D-5): attempts, backoff, TTL, dedup window, park cool-off and
// the per-invocation in-flight cap. Every Declaration carries one, in full —
// a kind does not merge a partial override onto its queue's policy, because
// D-5's own table already varies TTL (not only attempts and backoff) across
// the "out" family's three kinds; see DefaultInventory's doc comment for why
// this package models a kind as its own complete Declaration rather than a
// sparse override.
type Policy struct {
	Attempts int
	Backoff  Backoff
	// TTL bounds how long a task may sit Queued before it expires unrun.
	// Zero means no TTL.
	TTL time.Duration
	// DedupWindow is how long a Succeeded task keeps suppressing a fresh
	// Submit under the same CommandID.
	DedupWindow time.Duration
	// ParkCoolOff is how long a Dead task keeps suppressing a fresh Submit.
	// Zero is D-5's "never parked": the id is never suppressed by a dead
	// task at all.
	ParkCoolOff time.Duration
	// InFlightCapPerInvocation bounds how many of one InvocationID's tasks
	// may be Running at once, on this queue — the cap a bulk batch paces
	// itself against. Zero means uncapped.
	InFlightCapPerInvocation int
	// DeliveryTTL, when positive, makes the queue a HAND-OVER queue (design
	// D-17). A claim is the consumer's acknowledgement: from it the message is
	// the consumer's and is never offered again, and the lease it holds runs
	// DeliveryTTL, not the bus-wide lease. A message with no report when that
	// passes is failed, and a failure is final: there are no attempts and no
	// backoff, because the consumer retries against its own surface until the
	// TTL. Zero keeps the lease-and-retry queue the other declarations are.
	DeliveryTTL time.Duration
	// AckWait, when positive, is how long a claim's lease runs before the
	// broker hands the message to another consumer, instead of the bus-wide
	// lease. A queue whose handler can run longer than the bus-wide lease (a
	// conversation's run) declares one that outlives the handler. Zero uses
	// the bus-wide lease.
	AckWait time.Duration
	// NeverDrop makes the queue's messages durable past every limit another
	// queue lives with: a failure of ANY code, retryable or not, retries after
	// its backoff and never ends the task dead, so the dead-letter drop does
	// not exist for it, and Attempts bounds nothing. A task leaves the queue
	// only by Settle, or by Purge of its key. A backend keeps the queue's
	// records where no age limit can remove them (design D1 of
	// conversation-inputs-on-convoy-queues). Pair it with TTL zero.
	NeverDrop bool
}

// Declaration is one row of the closed queue inventory (design D-5): a
// Queue, the Kind it governs (KindDefault for a queue with none), and that
// combination's full Policy.
type Declaration struct {
	Queue  Queue
	Kind   Kind
	Policy Policy
}

// The named queues of the default inventory. Usage code refers to these
// constants, never a raw queue string.
const (
	QueueConversation Queue = "conv"
	QueueSignal       Queue = "in.signal"
	// QueueConversationInput is the input family (design D1/D2 of
	// conversation-inputs-on-convoy-queues): one convoy queue per
	// conversation, the conversation's name the key. Its messages are a
	// person's words and cannot be derived again, so it is declared
	// NeverDrop.
	QueueConversationInput Queue = "in.conversation"
)

// The input family's timing. A run can last the runtime's RUN_TIMEOUT_MS
// default, and the broker redelivers a message nobody acknowledges within the
// ack wait, so the ack wait outlives a run by a margin (design D6). The dedup
// window outlasts the longest retry of a submit, since the family has no
// processed-id list behind it (design D9).
const (
	InputRunLimit    = time.Hour
	InputAckMargin   = 5 * time.Minute
	InputAckWait     = InputRunLimit + InputAckMargin
	InputDedupWindow = 24 * time.Hour
)

// OutFamily is the Queue DefaultInventory declares the "out.<channel>"
// queues' policies under (design D-5): one queue per Channel resource, named
// for the Channel (out.console, out.home-telegram). A concrete queue never
// appears in the inventory itself — see familyOf.
const OutFamily Queue = "out"

const outFamilyPrefix = "out."

// familyOf maps a concrete runtime Queue to the Queue its Declaration is
// filed under: every "out.<channel>" queue shares the "out" family's
// three kinds, because the Channels the manager will ever route through are
// not a closed set the inventory can enumerate, while the kinds of outbound
// send ARE (design D-5's three out.<channel> rows). Every other queue is its
// own family.
func familyOf(q Queue) Queue {
	if strings.HasPrefix(string(q), outFamilyPrefix) {
		return OutFamily
	}
	return q
}

// OutQueue names the queue one Channel resource's sends travel on. The
// argument is the Channel's name, not its adapter: an adapter serving several
// Channels drains all of their queues.
func OutQueue(channel string) Queue {
	return Queue(outFamilyPrefix + channel)
}

// DefaultInventory is the closed queue inventory (design D-5), with its
// starting values — numbers the proposal names explicitly as provisional,
// settled later by the bench and the system lanes, and every one a chart
// value by the time task 8 wires it in. This function, not a package-level
// var, is the inventory's home: each call returns a fresh slice of value
// (not pointer) Declarations, so a caller that needs to parameterize one
// field — task 5's wiring sets the delete-conversation TTL from the same
// config the finalizer's own grace period reads, rather than duplicating
// the number — edits its own copy without racing every other caller or
// test.
//
// Seven entries: "conv", "in.signal" and "in.conversation" each
// have one policy (KindDefault); the "out" family has four, one per kind,
// each a COMPLETE Declaration rather than a sparse override of attempts and
// backoff alone — the table's own TTL column already varies across them
// (none, 2 minutes, the finalizer's grace), so an override limited to
// attempts and backoff could not express it. The judgment call, and why: a
// queue name per kind (three out.* Declarations sharing one family) reads
// cleaner here than a nested override map that still needed an escape
// hatch for TTL.
func DefaultInventory() []Declaration {
	return append(inboundDeclarations(), outboundDeclarations()...)
}

// inboundDeclarations is the queues work enters through: "conv", "in.signal"
// and the input family "in.conversation".
func inboundDeclarations() []Declaration {
	return []Declaration{
		{
			// Key: the root conversation. In-flight cap paces a bulk batch
			// (a console bulk close, a cascade) sharing one InvocationID.
			// No AckWait: this queue's handler opens or acts on the
			// conversation and returns; the long-running run is the
			// in.conversation family's, which declares the longer lease.
			Queue: QueueConversation,
			Kind:  KindDefault,
			Policy: Policy{
				Attempts:                 5,
				Backoff:                  Backoff{Min: time.Second, Max: 30 * time.Second, Jitter: true},
				TTL:                      0,
				DedupWindow:              time.Minute,
				ParkCoolOff:              5 * time.Minute,
				InFlightCapPerInvocation: 5,
			},
		},
		{
			// Key: source + initiationId.
			Queue: QueueSignal,
			Kind:  KindDefault,
			Policy: Policy{
				Attempts:    5,
				Backoff:     Backoff{Min: time.Second, Max: 30 * time.Second, Jitter: true},
				TTL:         0,
				DedupWindow: time.Minute,
				ParkCoolOff: 5 * time.Minute,
			},
		},
		{
			// Key: the conversation name. NeverDrop: no time to live, a retry
			// with no limit that never dead-letters, records in a store with no
			// age limit, and an ack wait that outlives a run. Never parked, so an
			// id is never held back by a dead task.
			Queue: QueueConversationInput,
			Kind:  KindDefault,
			Policy: Policy{
				Backoff:     Backoff{Min: time.Second, Max: 30 * time.Second, Jitter: true},
				TTL:         0,
				DedupWindow: InputDedupWindow,
				ParkCoolOff: 0,
				AckWait:     InputAckWait,
				NeverDrop:   true,
			},
		},
	}
}

// outboundDeclarations is the "out" family, one Declaration per kind.
func outboundDeclarations() []Declaration {
	return []Declaration{
		{
			// Key: the conversation (the queue is the channel). Run replies, input
			// cards and notices that are re-derived on every pass. A hand-over
			// queue (design D-17): the consumer acknowledges, delivers with its own
			// retries within DeliveryTTL, then reports; a failure is final.
			Queue: OutFamily,
			Kind:  KindOutStable,
			Policy: Policy{
				Attempts:    1,
				DedupWindow: time.Minute,
				ParkCoolOff: 5 * time.Minute,
				DeliveryTTL: 10 * time.Minute,
			},
		},
		{
			// Key: the conversation (the queue is the channel). Acks and notices — fire and
			// forget, so a short TTL keeps a restart from delivering a
			// stale one.
			Queue: OutFamily,
			Kind:  KindOutEphemeral,
			Policy: Policy{
				Attempts:    1,
				TTL:         2 * time.Minute,
				DedupWindow: 30 * time.Second,
				ParkCoolOff: time.Minute,
				DeliveryTTL: 2 * time.Minute,
			},
		},
		{
			// Key: the conversation (the queue is the channel). ensure-topic and
			// close-topic: the topic id travels back in the consumer's done report.
			Queue: OutFamily,
			Kind:  KindOutTopic,
			Policy: Policy{
				Attempts:    1,
				DedupWindow: time.Minute,
				ParkCoolOff: 5 * time.Minute,
				DeliveryTTL: 5 * time.Minute,
			},
		},
		{
			// Key: the conversation (the queue is the channel). TTL approximates the
			// finalizer's own grace period — the two must be kept equal
			// operationally. The constant here is a starting value;
			// whatever constructs a Transport for the manager should override
			// it from the same config the finalizer reads, rather than
			// the two drifting apart (left for task 5's wiring).
			Queue: OutFamily,
			Kind:  KindOutDeleteConversation,
			Policy: Policy{
				Attempts:    1,
				TTL:         5 * time.Minute,
				DedupWindow: 0,
				ParkCoolOff: 0, // D-5: never parked.
				DeliveryTTL: 5 * time.Minute,
			},
		},
	}
}

// Resolve finds the Declaration governing (queue, kind) in inv, matching
// queue by family (see familyOf) and kind exactly.
func Resolve(inv []Declaration, queue Queue, kind Kind) (Declaration, bool) {
	family := familyOf(queue)
	for _, d := range inv {
		if d.Queue == family && d.Kind == kind {
			return d, true
		}
	}
	// A queue's KindDefault declaration is its default policy: a kind not
	// individually declared inherits it (design D16). One queue policy covers
	// the many command types routed to it.
	for _, d := range inv {
		if d.Queue == family && d.Kind == KindDefault {
			return d, true
		}
	}
	return Declaration{}, false
}

// CountsTowardStats reports whether a task of taskKind on queue is counted by
// Stats(queue, statKind). A task counts under its own kind; and under
// KindDefault when the queue's inventory declares no policy for that kind
// individually — the same fallback Resolve applies (design D16: one queue
// policy covers the many command types routed to it), so a typed command
// whose kind is its type name still shows up in its queue's default counters.
func CountsTowardStats(queue Queue, taskKind, statKind Kind) bool {
	if taskKind == statKind {
		return true
	}
	if statKind != KindDefault {
		return false
	}
	d, ok := Resolve(DefaultInventory(), queue, taskKind)
	return ok && d.Kind == KindDefault
}
