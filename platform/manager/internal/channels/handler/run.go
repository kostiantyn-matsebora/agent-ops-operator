package handler

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
)

// Run drives this process's half of the command bus's "out" family that
// Claim/Complete do not cover on their own (design D-10):
//
//   - the watch-fed mirror Pending/Settled/Stats read, kept current for
//     transitions this process did not itself make (another replica's
//     Settle/Fail, the bus's own lease-lapse or TTL reaping);
//   - one consumer.Pool per channel queue whose adapter is registered with the
//     Registry as an in-process implementation ("in-process providers become a
//     consumer consuming out.<channel>"). Channels appear at run time, so a
//     pool starts when its channel is first learned. Today's Registry carries
//     no production registration (platform/console is an EXTERNAL adapter), so
//     this is exercised only by whatever a future in-process type or a test
//     registers, but the mechanism is real.
//
// Registered once from cmd/manager as a manager.RunnableFunc, on EVERY
// replica — never gated on leader election, the same posture every other
// consumer.Pool in this process already has. Blocks until ctx ends. A nil
// Transport runs nothing.
func (q *OpQueue) Run(ctx context.Context) error {
	if q.Transport == nil {
		return nil
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		q.watchMirror(ctx)
	}()
	defer wg.Wait()
	if q.Registry == nil {
		return nil
	}

	q.mu.Lock()
	q.init()
	wake := q.poolWake
	q.mu.Unlock()
	started := map[string]bool{}
	for {
		if err := q.startInProcessPools(ctx, &wg, started); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		}
	}
}

// startInProcessPools starts a consumer for every learned channel whose
// adapter has a registered in-process factory and that has none yet.
func (q *OpQueue) startInProcessPools(ctx context.Context, wg *sync.WaitGroup, started map[string]bool) error {
	concurrency := q.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	q.mu.Lock()
	snapshot := make(map[string]string, len(q.channelAdapter))
	for ch, adapter := range q.channelAdapter {
		snapshot[ch] = adapter
	}
	q.mu.Unlock()
	for channel, adapter := range snapshot {
		if started[channel] {
			continue
		}
		factory := q.Registry.Resolve(adapter)
		if factory == nil {
			continue
		}
		pool, err := consumer.New(consumer.Config{
			Transport: q.Transport, Queue: command.OutQueue(channel),
			Handler:     q.inProcessHandler(adapter, factory),
			Concurrency: concurrency,
			ConsumerID:  "in-process-" + channel,
		})
		if err != nil {
			return fmt.Errorf("in-process consumer for channel %q (adapter %q): %w", channel, adapter, err)
		}
		started[channel] = true
		wg.Add(1)
		go func(p *consumer.Pool) {
			defer wg.Done()
			_ = p.Run(ctx)
		}(pool)
	}
	return nil
}

// watchMirror consumes Transport.Feed for the lifetime of ctx, applying every
// transition to the local pending/settled mirror and learning every
// "out.<channel>" queue it sees — the cross-replica half of the channel->
// adapter map (this process's own Enqueue/Claim calls are the single-process
// half, noteChannel). The feed names the queue, not its adapter, so the first
// event of an unknown channel reads the task once for the adapter its payload
// carries.
func (q *OpQueue) watchMirror(ctx context.Context) {
	events, err := q.Transport.Feed(ctx, 0)
	if err != nil {
		log.FromContext(ctx).Error(err, "open command bus feed for the out-queue mirror")
		return
	}
	for ev := range events {
		q.markFromState(string(ev.CommandID), ev.State)
		if channel, ok := strings.CutPrefix(string(ev.Queue), outFamilyQueuePrefix); ok && !q.knowsChannel(channel) {
			q.learnChannel(ctx, channel, ev.UID)
		}
	}
}

// learnChannel resolves a channel's adapter from one of its tasks' payloads.
func (q *OpQueue) learnChannel(ctx context.Context, channel, taskUID string) {
	task, err := q.Transport.GetTask(ctx, taskUID)
	if err != nil {
		return // the next event of this channel tries again
	}
	op, err := decodeOp(string(task.CommandID), task.Payload)
	if err != nil {
		return
	}
	q.noteChannel(channel, op.channelType)
}

// outFamilyQueuePrefix mirrors command.OutQueue's own "out." prefix —
// restated rather than imported as a function call, since watchMirror needs
// the inverse (strip the prefix), which commandbus does not export.
const outFamilyQueuePrefix = "out."

// inProcessHandler adapts one Registry-registered Provider onto
// consumer.HandlerFunc: decode, execute exactly as an external adapter
// would from the SAME payload, then run the SAME side effects Complete runs
// for an externally-claimed op — an in-process provider is a second
// renderer, never a second completion path.
func (q *OpQueue) inProcessHandler(adapter string, factory ProviderFactory) consumer.HandlerFunc {
	return func(ctx context.Context, task command.Task) error {
		op, err := decodeOp(string(task.CommandID), task.Payload)
		if err != nil {
			return consumer.WithCode(command.CodeInvalidCommand, err)
		}
		op.channelType = adapter

		res := executeInProcess(ctx, factory, op)

		q.Activity.Emit(completedEvent(op, res))

		if handlerErr := q.runSideEffects(ctx, op, res); handlerErr != nil {
			return consumer.WithCode(command.CodeInternal, handlerErr)
		}
		if res.Error != "" {
			return consumer.WithCode(command.CodeUnavailable, errors.New(res.Error))
		}
		return nil
	}
}

// executeInProcess runs one op against the in-process provider the factory
// builds for its channel, folding any failure into the result's Error.
func executeInProcess(ctx context.Context, factory ProviderFactory, op *Op) domain.OpResult {
	res := domain.OpResult{}
	provider, err := factory(ctx, op.Channel)
	if err == nil {
		res.ThreadID, err = perform(ctx, provider, op)
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

// perform asks the provider to do what the op says, returning the thread id an
// ensure-topic created. An op kind a provider has nothing to do for is a no-op.
func perform(ctx context.Context, provider Provider, op *Op) (threadID string, err error) {
	switch op.Kind {
	case domain.OpEnsureTopic:
		if op.Topic != nil {
			return provider.EnsureTopic(ctx, *op.Topic)
		}
	case domain.OpSend:
		if op.Message != nil {
			return "", provider.Send(ctx, op.ThreadID, *op.Message)
		}
	case domain.OpCloseTopic:
		if closer, ok := provider.(TopicCloser); ok && op.ThreadID != nil {
			return "", closer.CloseTopic(ctx, *op.ThreadID)
		}
	case domain.OpDeleteConversation:
		// The reported fact needs no provider call: an in-process provider has
		// no thread of its own to tell.
	}
	return "", nil
}

// QueueStat is one adapter's outstanding-op picture: how deep, how old, and
// WHICH op is the oldest of each kind. The identities live here rather than in
// a metric label, because a conversation or op id as a label grows series
// without bound — metrics answer "how deep, how old", this answers "which one".
type QueueStat struct {
	Adapter string `json:"adapter"`
	// Queued ops wait for an adapter to claim them: deep-and-old means nothing
	// is polling.
	Queued int `json:"queued"`
	// Claimed ops were taken and never completed: deep-and-old means an adapter
	// is wedged mid-delivery. The two failure modes look identical from outside,
	// which is exactly why they are counted apart.
	Claimed             int     `json:"claimed"`
	OldestQueuedOpID    string  `json:"oldestQueuedOpId,omitempty"`
	OldestQueuedAgeSecs float64 `json:"oldestQueuedAgeSeconds,omitempty"`
	OldestQueuedConv    string  `json:"oldestQueuedConversation,omitempty"`

	OldestClaimedOpID    string  `json:"oldestClaimedOpId,omitempty"`
	OldestClaimedAgeSecs float64 `json:"oldestClaimedAgeSeconds,omitempty"`
	OldestClaimedConv    string  `json:"oldestClaimedConversation,omitempty"`
}

// Stats snapshots the queue per adapter, aggregating over every channel queue
// the adapter serves and over the three command.Kind values the "out"
// family declares (design D-5) — command.Transport.Stats answers one (queue,
// kind) pair at a time, so this is three calls per channel queue. The console's
// queue view stays per adapter, whatever the queue's own granularity.
//
// channelAdapter (noteChannel/watchMirror) is this method's own answer to a
// real gap: command.Transport has no "list every out.<channel> queue in use" call
// (D-5's inventory is closed over KIND, never over the open set of channels a
// deployment may ever route through). A channel this process has never
// enqueued onto or claimed from, and whose Feed events this process's
// watchMirror has not yet seen, is simply absent here, exactly as the old
// in-memory map was empty for an adapter it had never heard from.
func (q *OpQueue) Stats() []QueueStat {
	q.mu.Lock()
	byAdapter := map[string][]string{}
	for channel, adapter := range q.channelAdapter {
		byAdapter[adapter] = append(byAdapter[adapter], channel)
	}
	q.mu.Unlock()

	ctx := context.Background()
	out := make([]QueueStat, 0, len(byAdapter))
	for adapter, channels := range byAdapter {
		st := QueueStat{Adapter: adapter}
		for _, channel := range channels {
			q.addChannelStats(ctx, &st, channel)
		}
		if st.Queued == 0 && st.Claimed == 0 {
			continue // pruned -- nothing outstanding reads as absent, as it always has
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter < out[j].Adapter })
	return out
}

// addChannelStats folds one channel queue's counts into its adapter's stat,
// keeping the oldest queued and the oldest claimed op across all of them.
func (q *OpQueue) addChannelStats(ctx context.Context, st *QueueStat, channel string) {
	queue := command.OutQueue(channel)
	for _, kind := range outKinds() {
		bs, err := q.Transport.Stats(ctx, queue, kind)
		if err != nil {
			log.FromContext(ctx).Error(err, "channel op stats", "channel", channel, "kind", kind)
			continue
		}
		st.Queued += bs.Pending + bs.Scheduled
		st.Claimed += bs.Running
		if bs.Pending > 0 && bs.OldestPendingAge.Seconds() >= st.OldestQueuedAgeSecs {
			st.OldestQueuedOpID = string(bs.OldestPendingID)
			st.OldestQueuedConv = domain.ConversationFromKey(bs.OldestPendingKey)
			st.OldestQueuedAgeSecs = bs.OldestPendingAge.Seconds()
		}
		if bs.Running > 0 && bs.OldestRunningAge.Seconds() >= st.OldestClaimedAgeSecs {
			st.OldestClaimedOpID = string(bs.OldestRunningID)
			st.OldestClaimedConv = domain.ConversationFromKey(bs.OldestRunningKey)
			st.OldestClaimedAgeSecs = bs.OldestRunningAge.Seconds()
		}
	}
}
