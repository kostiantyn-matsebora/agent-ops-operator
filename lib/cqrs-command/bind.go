package command

import "context"

// Bind fixes a transport to one lane, returning a view whose queue-taking
// methods all use that lane. It is the boundary where infra wiring names a
// queue (design D16): the processor binds to the result and never names a
// queue itself. The queue is the transport's private shape — NATS subjects
// and convoy queues, another broker its own — and stays below the processor.
//
// The underlying backend is unchanged and stays queue-aware; the conformance
// suite tests it directly. Bind only narrows the view the processor sees.
func Bind(t Transport, lane Queue) Transport {
	b := &boundTransport{t: t, lane: lane}
	r, renews := t.(Renewer)
	kc, claims := t.(KeyClaimer)
	kw, waits := t.(KeyWaiter)
	switch {
	case claims && waits:
		v := &boundKeyWaitTransport{boundKeyTransport: &boundKeyTransport{boundTransport: b, kc: kc}, kw: kw}
		if renews {
			return &renewingKeyWaitTransport{boundKeyWaitTransport: v, Renewer: r}
		}
		return v
	case claims:
		v := &boundKeyTransport{boundTransport: b, kc: kc}
		if renews {
			return &renewingKeyTransport{boundKeyTransport: v, Renewer: r}
		}
		return v
	case waits:
		v := &boundWaitTransport{boundTransport: b, kw: kw}
		if renews {
			return &renewingWaitTransport{boundWaitTransport: v, Renewer: r}
		}
		return v
	case renews:
		return &renewingTransport{boundTransport: b, Renewer: r}
	}
	return b
}

// The renewing views offer Renewer exactly when the transport underneath does.
// Renew names a task by uid and lease, never a queue, so it passes through
// unchanged and each view is its variant plus the wrapped Renewer.
type renewingTransport struct {
	*boundTransport
	Renewer
}

type renewingKeyTransport struct {
	*boundKeyTransport
	Renewer
}

type renewingWaitTransport struct {
	*boundWaitTransport
	Renewer
}

type renewingKeyWaitTransport struct {
	*boundKeyWaitTransport
	Renewer
}

type boundTransport struct {
	t    Transport
	lane Queue
}

func (b *boundTransport) Submit(ctx context.Context, req SubmitRequest) (Task, error) {
	req.Queue = b.lane
	return b.t.Submit(ctx, req)
}

func (b *boundTransport) Claim(ctx context.Context, _ Queue, consumerID string) (Task, error) {
	return b.t.Claim(ctx, b.lane, consumerID)
}

func (b *boundTransport) Settle(ctx context.Context, uid, token string) error {
	return b.t.Settle(ctx, uid, token)
}

func (b *boundTransport) Fail(ctx context.Context, uid, token string, code ErrorCode, detail string) error {
	return b.t.Fail(ctx, uid, token, code, detail)
}

func (b *boundTransport) GetTask(ctx context.Context, uid string) (Task, error) {
	return b.t.GetTask(ctx, uid)
}

func (b *boundTransport) DeadLetters(ctx context.Context, _ Queue) ([]Task, error) {
	return b.t.DeadLetters(ctx, b.lane)
}

func (b *boundTransport) Running(ctx context.Context, _ []Queue, after CommandID) ([]Task, error) {
	return b.t.Running(ctx, []Queue{b.lane}, after)
}

func (b *boundTransport) Feed(ctx context.Context, resume Sequence) (<-chan TaskEvent, error) {
	return b.t.Feed(ctx, resume)
}

func (b *boundTransport) Peek(ctx context.Context, _ Queue, limit int) ([]Task, error) {
	return b.t.Peek(ctx, b.lane, limit)
}

func (b *boundTransport) Acknowledge(ctx context.Context, _ Queue, id CommandID, holder string) (Task, error) {
	return b.t.Acknowledge(ctx, b.lane, id, holder)
}

func (b *boundTransport) Stats(ctx context.Context, _ Queue, kind Kind) (QueueStats, error) {
	return b.t.Stats(ctx, b.lane, kind)
}

func (b *boundTransport) Purge(ctx context.Context, _ Queue, key Key) error {
	return b.t.Purge(ctx, b.lane, key)
}

// boundKeyTransport is the bound view of a transport that also claims by key,
// so the view offers KeyClaimer exactly when the transport underneath does.
type boundKeyTransport struct {
	*boundTransport
	kc KeyClaimer
}

// ClaimKey narrows the wrapped transport's own ClaimKey to the lane.
func (b *boundKeyTransport) ClaimKey(ctx context.Context, _ Queue, key Key, consumerID string) (Task, error) {
	return b.kc.ClaimKey(ctx, b.lane, key, consumerID)
}

var _ KeyClaimer = (*boundKeyTransport)(nil)

// boundKeyWaitTransport is the bound view of a transport that claims by key AND
// lists one key's waiting messages, so the view offers KeyWaiter exactly when
// the transport underneath does.
type boundKeyWaitTransport struct {
	*boundKeyTransport
	kw KeyWaiter
}

// WaitingKey narrows the wrapped transport's own WaitingKey to the lane.
func (b *boundKeyWaitTransport) WaitingKey(ctx context.Context, _ Queue, key Key, limit int) ([]Task, error) {
	return b.kw.WaitingKey(ctx, b.lane, key, limit)
}

var _ KeyWaiter = (*boundKeyWaitTransport)(nil)

// boundWaitTransport is the bound view of a transport that lists one key's
// waiting messages but does not claim by key, so KeyWaiter is offered
// independently of KeyClaimer.
type boundWaitTransport struct {
	*boundTransport
	kw KeyWaiter
}

// WaitingKey narrows the wrapped transport's own WaitingKey to the lane.
func (b *boundWaitTransport) WaitingKey(ctx context.Context, _ Queue, key Key, limit int) ([]Task, error) {
	return b.kw.WaitingKey(ctx, b.lane, key, limit)
}

var _ KeyWaiter = (*boundWaitTransport)(nil)
