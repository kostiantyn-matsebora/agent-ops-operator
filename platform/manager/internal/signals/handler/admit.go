package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	wiring "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// cooldownReadTimeout bounds the one store read that rebuilds a window. The
// per-source lock is held across it, so an unreachable backend must fail the
// pass (which repeats) rather than hold every signal of the source behind it.
var cooldownReadTimeout = 10 * time.Second //nolint:gochecknoglobals // a variable so a test can bound the read

// admitted is what the pre-fan-out decisions left: the claimants to snapshot,
// the way to undo the cooldown they spent, or that the signal ended Dropped.
type admitted struct {
	claimants []wiring.Claimant
	rollback  func()
	dropped   bool
}

// admission is one signal's pre-fan-out decisions, in the spec's order: the
// addressed target, the source's Ready claimants, unclaimed, ambiguous,
// cooldown (checked and spent atomically per source), capacity.
type admission struct {
	h      *Consumer
	sig    *store.SignalRecord
	source *agentopsv1alpha1.SignalSource
	isChat bool
	// channel is the chat surface the signal came from, empty when it names
	// none that exists.
	channel string
}

// admit makes the pre-fan-out decisions (spec steps 1-4). It returns the
// claimants to snapshot, or dropped=true after recording the drop on sig.
func (h *Consumer) admit(ctx context.Context, sig *store.SignalRecord, source *agentopsv1alpha1.SignalSource) (admitted, error) {
	a := &admission{h: h, sig: sig, source: source, isChat: sig.Kind == domain.KindChat}
	if a.isChat {
		a.channel = a.channelOf(ctx)
		if a.channel == "" {
			a.drop(ctx, domain.DropUnaddressable, activity.CodeUnaddressable,
				"chat signal names no existing Channel — nowhere to answer")
			return admitted{dropped: true}, nil
		}
	}
	out, err := a.chooseClaimants(ctx)
	if err != nil || out.dropped {
		return out, err
	}
	if a.isChat {
		return a.checkCapacity(ctx, out)
	}
	return out, nil
}

// chooseClaimants resolves who the signal fans out to: the one it addresses
// by name, or every Ready claimant of its source — and, for the unaddressed,
// spends the source's cooldown.
func (a *admission) chooseClaimants(ctx context.Context) (admitted, error) {
	target, task, err := a.addressedTarget(ctx)
	if err != nil {
		return admitted{}, err
	}
	if target != "" || task != "" {
		return a.addressed(ctx, target)
	}
	return a.unaddressed(ctx)
}

func (a *admission) addressed(ctx context.Context, name string) (admitted, error) {
	target, err := a.h.Peers.Claimant(ctx, "", name)
	if err != nil {
		return admitted{}, fmt.Errorf("resolve addressed %q: %w", name, err)
	}
	if target == nil {
		a.tell(ctx, domain.UnknownTargetNotice(name))
		a.drop(ctx, domain.DropUnclaimed, activity.CodeUnclaimed,
			fmt.Sprintf("addressed pipeline or coordinator %q does not exist", name))
		return admitted{dropped: true}, nil
	}
	return admitted{claimants: []wiring.Claimant{*target}}, nil
}

func (a *admission) unaddressed(ctx context.Context) (admitted, error) {
	claimants, err := a.h.Peers.ClaimantsOf(ctx, a.source.Name)
	if err != nil {
		return admitted{}, fmt.Errorf("list the claimants of %q: %w", a.source.Name, err)
	}
	switch domain.Judge(a.isChat, len(claimants)) {
	case domain.VerdictUnclaimed:
		a.tell(ctx, domain.UnwiredNotice(a.source.Name))
		a.drop(ctx, domain.DropUnclaimed, activity.CodeUnclaimed,
			"source not served by any Ready pipeline or Coordinator (Wired=False) — signal dropped")
		return admitted{dropped: true}, nil
	case domain.VerdictAmbiguous:
		a.tell(ctx, domain.AmbiguousNotice(servers(claimants)))
		a.drop(ctx, domain.DropAmbiguous, activity.CodeAmbiguous,
			"several Ready pipelines or coordinators serve this chat source — the message names none of them")
		return admitted{dropped: true}, nil
	case domain.VerdictProceed:
	}
	spent, rollback, err := a.h.spendCooldown(ctx, a.source, a.sig)
	if err != nil {
		return admitted{}, err
	}
	if !spent {
		// The high-volume case — a flapping alert re-delivered inside its
		// window. Recorded on the Signal, not an event: it is never loud.
		a.sig.DropBeforeFanOut(domain.DropCooldown)
		return admitted{dropped: true}, nil
	}
	return admitted{claimants: claimants, rollback: rollback}, nil
}

func servers(claimants []wiring.Claimant) []domain.Server {
	out := make([]domain.Server, 0, len(claimants))
	for _, c := range claimants {
		out = append(out, domain.Server{Name: c.Name, Profile: c.Profile})
	}
	return out
}

// checkCapacity declines a chat signal at once on a full pending backlog: a
// person is waiting on the surface they typed on, addressed chat included.
func (a *admission) checkCapacity(ctx context.Context, out admitted) (admitted, error) {
	full, err := a.h.Peers.BacklogFull(ctx)
	if err != nil {
		rollbackIf(out.rollback)
		return admitted{}, err
	}
	if !full {
		return out, nil
	}
	rollbackIf(out.rollback)
	a.tell(ctx, domain.CapacityNotice())
	a.drop(ctx, domain.DropCapacity, activity.CodeAtCapacity, "pending conversation backlog is full — signal dropped")
	return admitted{dropped: true}, nil
}

func rollbackIf(f func()) {
	if f != nil {
		f()
	}
}

// addressedTarget parses a chat signal's payload for the `/<name> <task>`
// form. Both empty for any other text — including a command that only answers
// (the listing, /close, /exit, a bare /<name>), which /signal/inbound answers
// in place and never stores.
func (a *admission) addressedTarget(ctx context.Context) (name, task string, err error) {
	return a.h.addressedTarget(ctx, a.sig)
}

func (h *Consumer) addressedTarget(ctx context.Context, sig *store.SignalRecord) (name, task string, err error) {
	if sig.Kind != domain.KindChat {
		return "", "", nil
	}
	text, err := h.Peers.ChatText(ctx, strings.TrimSpace(sig.Payload))
	if err != nil {
		return "", "", fmt.Errorf("read the chat text of %s: %w", sig.Name, err)
	}
	if !text.Addressed || text.AnswersInPlace {
		return "", "", nil
	}
	return text.Target, text.Task, nil
}

// channelOf resolves the Channel a chat signal came from: its name, or empty
// when the signal names none or the Channel does not exist.
func (a *admission) channelOf(ctx context.Context) string {
	name := a.sig.Labels[agentopsv1alpha1.LabelChatChannel]
	if name == "" || !a.h.Peers.ChannelExists(ctx, name) {
		return ""
	}
	return name
}

// tell posts one notice on the surface a chat signal came from, linked to the
// message that provoked it when the adapter supplied a handle for one.
func (a *admission) tell(ctx context.Context, n domain.Notice) {
	if a.channel == "" {
		return
	}
	a.h.Peers.Notify(ctx, a.channel, a.sig.Labels[agentopsv1alpha1.LabelChatMessage], n)
}

// drop records a pre-fan-out drop on sig and surfaces it as loudly as the
// unwired drop always was: an activity event and a log line.
func (a *admission) drop(ctx context.Context, reason, code, detail string) {
	a.sig.DropBeforeFanOut(reason)
	a.h.loud(ctx, a.sig, activity.KindSignalDropped, code, detail)
}

// spendCooldown consults the source's cooldown for sig's initiationId and,
// when the id is fresh, spends it and records the window through the store.
// Consultation and spend are atomic per source (the book's lock), since the
// consumers of the pool share the map. The returned rollback undoes a spend
// whose Signal could not then be recorded. An error means the window could not
// be recovered: the pass is repeated rather than admitted against an empty
// window, which would re-open conversations for ids still inside theirs.
func (h *Consumer) spendCooldown(ctx context.Context, source *agentopsv1alpha1.SignalSource, sig *store.SignalRecord) (spent bool, rollback func(), err error) {
	if h.Cooldowns == nil {
		return true, nil, nil
	}
	unlock := h.Cooldowns.Lock(source.Name)
	defer unlock()
	var recoverErr error
	cd := h.Cooldowns.For(source.Name, func() *domain.Cooldown {
		var cd *domain.Cooldown
		cd, recoverErr = h.recoverCooldown(ctx, source, sig.Kind)
		return cd
	})
	if cd == nil {
		return false, nil, fmt.Errorf("recover the cooldown window of source %q: %w", source.Name, recoverErr)
	}
	id := sig.InitiationID
	if len(cd.Fresh([]string{id})) == 0 {
		return false, nil, nil
	}
	h.recordCooldown(ctx, source.Name, cd)
	return true, func() {
		defer h.Cooldowns.Lock(source.Name)()
		cd.Release(id)
		h.recordCooldown(ctx, source.Name, cd)
	}, nil
}

// recoverCooldown builds a source's cooldown window, RECOVERED from the
// state store on first use in this process. The in-memory map is the hot path;
// the store is the record, so a restart or a leader change mid-incident does
// not re-open conversations for signals still inside their window. It returns
// nil and the cause when the store cannot be read, which leaves the book unbuilt
// so the next pass asks again.
func (h *Consumer) recoverCooldown(ctx context.Context, source *agentopsv1alpha1.SignalSource, kind string) (*domain.Cooldown, error) {
	hours := domain.CooldownHours(source.Spec.CooldownHours, kind)
	if hours == 0 {
		// A disabled window has nothing to recover, and reading one would let a
		// store error fail a pass that could not fail before.
		return domain.RecoverCooldown(0, nil), nil
	}
	readCtx, cancel := context.WithTimeout(ctx, cooldownReadTimeout)
	defer cancel()
	window, err := store.GetCooldownWindow(readCtx, h.CooldownWindows, source.Name)
	if err != nil {
		return nil, err
	}
	return domain.RecoverCooldown(hours, window), nil
}

// recordCooldown writes the cooldown window back through the store. A failed
// write is logged, never fatal: the cooldown window still holds in memory, and
// failing the pass over it would trade a duplicate investigation for a stuck
// signal.
func (h *Consumer) recordCooldown(ctx context.Context, sourceName string, cd *domain.Cooldown) {
	entries := domain.CooldownRecord(cd)
	if entries == nil {
		return
	}
	if err := store.PutCooldownWindow(ctx, h.CooldownWindows, sourceName, entries); err != nil {
		log.FromContext(ctx).Info("recording cooldown on the signal source failed; "+
			"the cooldown window holds in memory but will not survive a restart",
			"source", sourceName, "error", err.Error())
	}
}
