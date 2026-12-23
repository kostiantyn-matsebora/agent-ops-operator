// Package consumer runs a pool of goroutines claiming tasks off one
// command.Queue and dispatching each to a registered HandlerFunc,
// settling or failing it depending on the result (async-command-bus design
// D-1/D-2, task 4.2 of that change's tasks.md).
//
// One Pool runs on EVERY replica, never gated behind the leader-election
// Lease the chat/signal reconcilers still use — that is the whole point of
// moving work off the leader-only OpQueue (proposal.md's "Why"): the lease
// command.Transport.Claim hands back, not which process holds a Kubernetes
// Lease, is what makes a claim safe to run anywhere.
//
// This package registers no handler of its own. A later change (tasks.md
// sections 5/6) builds the real ones — ensure-topic, send, close-topic,
// delete-conversation, signal intake — and wires them in from cmd/manager.
package consumer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// HandlerFunc processes one claimed task. A nil return Settles it; a
// non-nil one Fails it, with the code codeFor derives (WithCode's explicit
// code, or command.ParseErrorCode(err.Error()) otherwise — design D-6:
// "an unknown code is recorded as internal").
type HandlerFunc func(ctx context.Context, task command.Task) error

// CodedError lets a handler say "this is command.CodeNotFound" rather
// than always falling through to CodeInternal (design D-6). Built by
// WithCode, never directly — a caller needs no field access, only
// errors.As to recognise one it did not create itself (a handler composing
// another's returned error).
type CodedError struct {
	code command.ErrorCode
	err  error
}

// WithCode wraps err so the pool's Fail call records code instead of
// deriving one from err's own message. Returns nil for a nil err — nothing
// to wrap, and a handler that returns WithCode(code, err) unconditionally
// (not only on a non-nil err) must still Settle on success.
func WithCode(code command.ErrorCode, err error) error {
	if err == nil {
		return nil
	}
	return &CodedError{code: code, err: err}
}

func (e *CodedError) Error() string { return e.err.Error() }
func (e *CodedError) Unwrap() error { return e.err }

// codeFor derives the command.ErrorCode a Fail call records for err:
// the code a CodedError carries, normalized exactly as Fail itself
// normalizes defensively, or — for a handler that did not call WithCode —
// ParseErrorCode on the error's own text.
func codeFor(err error) command.ErrorCode {
	var coded *CodedError
	if errors.As(err, &coded) {
		return command.ParseErrorCode(string(coded.code))
	}
	var qe *cqrs.Error
	if errors.As(err, &qe) && qe != nil {
		return qe.Code
	}
	return command.ParseErrorCode(err.Error())
}

// claimRetryInterval bounds how long the pool waits before asking Claim
// again after it returned an error that was NOT the context ending — a
// transient bus failure (e.g. the nats backend's own CAS conflict surfaced
// as an error rather than retried internally). Short: Claim's own internal
// loop already backs off waiting for a task to become claimable: this is
// only the fallback for the bus itself misbehaving.
const claimRetryInterval = time.Second

// DefaultHandlerTimeout bounds one message's processing when Config sets none.
// It is the bound the bus's lease has always been, so a handler that runs
// longer than it was never going to keep its message anyway.
const DefaultHandlerTimeout = 5 * time.Minute

// Config configures one Pool. Every field is required except ConsumerID.
type Config struct {
	// HandlerTimeout is the longest one message may be processed. At the
	// deadline the handler's context is cancelled and the attempt is failed with
	// a retryable code, so a message is never processed forever. Zero is
	// DefaultHandlerTimeout.
	HandlerTimeout time.Duration
	// Transport is claimed from and settled/failed against.
	Transport command.Transport
	// Queue is the one FIFO lane this pool claims from.
	Queue command.Queue
	// Handler processes a claimed task. Called with this Pool's Run
	// context — a handler that outlives it is a leak this pool makes no
	// attempt to bound.
	Handler HandlerFunc
	// Concurrency is how many goroutines claim from Queue at once. Must be
	// positive — New refuses zero or negative rather than silently running
	// no consumer at all.
	Concurrency int
	// ConsumerID names this replica's claims for a human reading a Lease's
	// Holder back (/state/tasks) — never consulted by Settle or Fail.
	// Defaults to the queue's own name when empty; one pool's goroutines
	// are distinguished from each other by an appended index, never by a
	// caller-supplied value.
	ConsumerID string
}

// Pool runs Config.Concurrency goroutines, each in its own claim/handle/
// settle-or-fail loop, until its Run context ends.
type Pool struct {
	cfg Config
}

// New validates cfg and returns a Pool ready to Run. Validating here,
// rather than inside Run, is what lets cmd/manager fail at startup — the
// same "stop before anything runs" posture stateBackendFromEnv and
// commandBusBackendFromEnv already hold.
func New(cfg Config) (*Pool, error) {
	if cfg.Transport == nil {
		return nil, errors.New("command/consumer: Config.Transport is nil")
	}
	if cfg.Queue == "" {
		return nil, errors.New("command/consumer: Config.Queue is empty")
	}
	if cfg.Handler == nil {
		return nil, errors.New("command/consumer: Config.Handler is nil")
	}
	if cfg.Concurrency <= 0 {
		return nil, fmt.Errorf("command/consumer: Config.Concurrency must be positive, got %d", cfg.Concurrency)
	}
	if cfg.ConsumerID == "" {
		cfg.ConsumerID = string(cfg.Queue)
	}
	return &Pool{cfg: cfg}, nil
}

// Run blocks, running Config.Concurrency claim loops until ctx is done,
// then waits for every goroutine's current claim to finish settling or
// failing before returning — never abandoning a task mid-handle just
// because the context ended under it. Matches the shape every other
// manager.RunnableFunc in cmd/manager already has (e.g. the state store's
// own expiry sweep).
func (p *Pool) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for i := 0; i < p.cfg.Concurrency; i++ {
		consumerID := fmt.Sprintf("%s-%d", p.cfg.ConsumerID, i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.loop(ctx, consumerID)
		}()
	}
	wg.Wait()
	return nil
}

// loop claims, handles and settles or fails, one task at a time, until ctx
// ends. A Claim error that is not ctx ending is the bus itself failing —
// logged and retried after claimRetryInterval rather than returning, since
// one goroutine giving up would silently shrink this pool's own configured
// concurrency for good.
func (p *Pool) loop(ctx context.Context, consumerID string) {
	logger := slog.Default().With("queue", p.cfg.Queue, "consumer", consumerID)
	for {
		task, err := p.cfg.Transport.Claim(ctx, p.cfg.Queue, consumerID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Error("claim failed, retrying", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(claimRetryInterval):
			}
			continue
		}
		p.settleOrFail(ctx, logger, task)
	}
}

// settleOrFail runs Handler on task and records its outcome. Errors from
// Settle/Fail themselves are logged, never returned — ErrLeaseLost is an
// expected at-least-once outcome (the task was already reclaimed or
// completed by another consumer), and any other error leaves the task for
// the bus's own reaping to resolve rather than crashing a goroutine that a
// transient store write must not be allowed to take down.
func (p *Pool) settleOrFail(ctx context.Context, logger *slog.Logger, task command.Task) {
	leaseToken := ""
	if task.Lease != nil {
		leaseToken = task.Lease.Token
	}
	err := p.handle(ctx, logger, task, leaseToken)
	if err == nil {
		if sErr := p.cfg.Transport.Settle(ctx, task.UID, leaseToken); sErr != nil && !errors.Is(sErr, command.ErrLeaseLost) {
			logger.Error("settle failed", "task", task.UID, "error", sErr)
		}
		return
	}
	if fErr := p.cfg.Transport.Fail(ctx, task.UID, leaseToken, codeFor(err), err.Error()); fErr != nil && !errors.Is(fErr, command.ErrLeaseLost) {
		logger.Error("fail failed", "task", task.UID, "error", fErr)
	}
}

// handle runs the handler under its deadline, keeping the lease alive while it
// works when the bus asks for that. A handler that overruns, or whose lease was
// taken from it, has its context cancelled; one that ignores the context is
// left behind and the attempt is failed without waiting for it.
func (p *Pool) handle(ctx context.Context, logger *slog.Logger, task command.Task, leaseToken string) error {
	timeout := p.cfg.HandlerTimeout
	if timeout <= 0 {
		timeout = DefaultHandlerTimeout
	}
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if r, ok := p.cfg.Transport.(command.Renewer); ok && task.Lease != nil {
		if every := time.Until(task.Lease.Until) / 3; every > 0 {
			go (&leaseRenewal{cancel: cancel, renewer: r, uid: task.UID, token: leaseToken, every: every, logger: logger}).run(hctx)
		}
	}
	done := make(chan error, 1)
	go func() { done <- p.cfg.Handler(hctx, task) }()
	select {
	case err := <-done:
		if err != nil && errors.Is(hctx.Err(), context.DeadlineExceeded) {
			return WithCode(command.CodeUnavailable, fmt.Errorf("handler timed out after %s: %w", timeout, err))
		}
		return err
	case <-hctx.Done():
		if ctx.Err() != nil {
			return ctx.Err() //nolint:wrapcheck // passed through unchanged: its text becomes the failure detail and code
		}
		logger.Info("handler did not stop at its deadline, failing the attempt", "task", task.UID, "timeout", timeout.String())
		return WithCode(command.CodeUnavailable, fmt.Errorf("handler timed out after %s", timeout))
	}
}

// leaseRenewal is what keeps one task's lease alive while its handler works.
type leaseRenewal struct {
	cancel  context.CancelFunc
	renewer command.Renewer
	uid     string
	token   string
	every   time.Duration
	logger  *slog.Logger
}

// run extends the lease every interval until ctx ends. A lease that is
// lost cancels the handler: another consumer may now hold the message.
func (lr *leaseRenewal) run(ctx context.Context) {
	t := time.NewTicker(lr.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := lr.renewer.Renew(ctx, lr.uid, lr.token); err != nil {
				if errors.Is(err, command.ErrLeaseLost) {
					lr.cancel()
					return
				}
				lr.logger.Debug("lease renewal failed, will retry", "task", lr.uid, "error", err.Error())
			}
		}
	}
}
