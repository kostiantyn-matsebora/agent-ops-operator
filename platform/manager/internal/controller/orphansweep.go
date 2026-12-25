package controller

import (
	"context"
	"errors"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// DefaultOrphanSweepInterval is how often the sweeper looks, and how long it
// waits after starting before the first look.
const DefaultOrphanSweepInterval = 5 * time.Minute

// orphanMinAge keeps the sweeper off an object created a moment ago, so it can
// never race a reconcile that is still building one.
const orphanMinAge = 2 * time.Minute

// OrphanSweeper deletes runtime pods and MCP ConfigMaps whose conversation has
// no record. It is the second net under the explicit release when conversations
// are not Kubernetes objects (ConversationReconciler.NoOwnerReference): there
// is no owner reference for the garbage collector to follow, so a pod whose
// record vanished while the manager was down, or whose delete event was missed,
// would otherwise stay until someone removed it by hand.
//
// It reads the record by name — the same read the reconciler makes — and acts
// only on a definite ErrNotFound, never on any other error, so an unreachable
// store sweeps nothing. The first look comes one interval after start, which
// lets a one-time import finish first.
type OrphanSweeper struct {
	Client        client.Client
	Conversations state.Collection[state.ConversationRecord]
	Namespace     string
	// Commands is the shared processor the sweep runs behind its ticker
	// trigger. main plugs it and calls RegisterCommands.
	Commands *command.Processor
	// LegacyConfigMapNamespaces are further namespaces whose MCP ConfigMaps are
	// swept too, and nothing else in them: an earlier release built them in the
	// control namespace, before runtime workloads moved to their own, and no
	// reconciler looks there any more. Empty when the two namespaces are one.
	LegacyConfigMapNamespaces []string
	// Interval is the period between sweeps; zero means
	// DefaultOrphanSweepInterval.
	Interval time.Duration
}

// OrphanSweepCommand is one sweep pass. The trigger (the leader-gated ticker)
// sends it; the handler is the pure domain Sweep.
type OrphanSweepCommand struct{}

// RegisterCommands registers the sweep handler on the shared processor.
func (s *OrphanSweeper) RegisterCommands() {
	_ = command.Register(s.Commands, func(c OrphanSweepCommand) (int, error) {
		return s.Sweep(context.Background(), time.Now())
	})
}

// Start runs until ctx ends. It is a manager Runnable, so it runs only on the
// replica holding the leader Lease.
func (s *OrphanSweeper) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultOrphanSweepInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	log := logf.FromContext(ctx).WithName("orphan-sweeper")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			n, err := command.Send[OrphanSweepCommand, int](s.Commands, OrphanSweepCommand{})
			if err != nil {
				log.Error(err, "orphan sweep")
			} else if n > 0 {
				log.Info("deleted orphaned conversation workloads", "count", n)
			}
		}
	}
}

// Sweep makes one pass and returns how many objects it deleted.
func (s *OrphanSweeper) Sweep(ctx context.Context, now time.Time) (int, error) {
	pods, err := s.sweepPods(ctx, now)
	if err != nil {
		return pods, err
	}
	cms, err := s.sweepConfigMaps(ctx, now)
	return pods + cms, err
}

// sweepPods lists by the conversation-ID label (conversation-identity
// Decision 7), never the display-name label: a pod outliving its own
// deleted conversation must never be adopted by a same-named NEW one just
// because the sweep happened to resolve "absent" by Name instead of ID.
func (s *OrphanSweeper) sweepPods(ctx context.Context, now time.Time) (int, error) {
	deleted := 0
	pods := &corev1.PodList{}
	if err := s.Client.List(ctx, pods, client.InNamespace(s.Namespace),
		client.HasLabels{runtimepod.LabelConversationID}); err != nil {
		return deleted, err
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if now.Sub(pod.CreationTimestamp.Time) < orphanMinAge {
			continue
		}
		ok, err := s.deleteIfOrphanedByID(ctx, pod, pod.Labels[runtimepod.LabelConversationID], client.GracePeriodSeconds(0))
		if err != nil {
			return deleted, err
		}
		if ok {
			deleted++
		}
	}
	return deleted, nil
}

func (s *OrphanSweeper) sweepConfigMaps(ctx context.Context, now time.Time) (int, error) {
	deleted := 0
	for _, ns := range append([]string{s.Namespace}, s.LegacyConfigMapNamespaces...) {
		n, err := s.sweepConfigMapsIn(ctx, now, ns)
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

func (s *OrphanSweeper) sweepConfigMapsIn(ctx context.Context, now time.Time, namespace string) (int, error) {
	deleted := 0
	cms := &corev1.ConfigMapList{}
	if err := s.Client.List(ctx, cms, client.InNamespace(namespace)); err != nil {
		return deleted, err
	}
	prefix := convMCPConfigMapName("")
	for i := range cms.Items {
		cm := &cms.Items[i]
		if !strings.HasPrefix(cm.Name, prefix) || now.Sub(cm.CreationTimestamp.Time) < orphanMinAge {
			continue
		}
		ok, err := s.deleteIfOrphaned(ctx, cm, strings.TrimPrefix(cm.Name, prefix))
		if err != nil {
			return deleted, err
		}
		if ok {
			deleted++
		}
	}
	return deleted, nil
}

// deleteIfOrphaned deletes obj when the named conversation has no record, and
// reports whether it did. Still Name-keyed, for the MCP ConfigMap sweep
// (sweepConfigMapsIn): a ConfigMap is named after the conversation's Name,
// never its ID, and renaming that would be its own, unrelated change.
func (s *OrphanSweeper) deleteIfOrphaned(ctx context.Context, obj client.Object, conversation string, opts ...client.DeleteOption) (bool, error) {
	gone, err := s.recordAbsent(ctx, conversation)
	if err != nil || !gone {
		return false, err
	}
	if err := s.Client.Delete(ctx, obj, opts...); err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	return true, nil
}

// recordAbsent is true only when the store says, definitely, that no record
// has this name. Any other outcome — found, or an error — is "do not delete".
func (s *OrphanSweeper) recordAbsent(ctx context.Context, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	_, _, err := s.Conversations.Get(ctx, state.Key(name))
	if err == nil {
		return false, nil
	}
	if errors.Is(err, state.ErrNotFound) {
		return true, nil
	}
	return false, err
}

// deleteIfOrphanedByID is deleteIfOrphaned's own ID-keyed twin, for a pod
// carrying LabelConversationID: resolving by ID (conversation-identity
// Decision 7) is what keeps a pod outliving its own deleted conversation
// from being adopted by a same-named NEW one — recordAbsentByID reports
// "no LIVE record of this exact ID", never "no record of this Name".
func (s *OrphanSweeper) deleteIfOrphanedByID(ctx context.Context, obj client.Object, id string, opts ...client.DeleteOption) (bool, error) {
	gone, err := s.recordAbsentByID(ctx, id)
	if err != nil || !gone {
		return false, err
	}
	if err := s.Client.Delete(ctx, obj, opts...); err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	return true, nil
}

// recordAbsentByID is true only when the store says, definitely, that no
// LIVE record carries this ID. An empty ID (an un-labelled or pre-upgrade
// pod) is never treated as absent — list(ctx, ByID, "") matches nothing by
// the index's own construction (state.ByID excludes an empty ID), which
// would otherwise read as "always orphaned".
func (s *OrphanSweeper) recordAbsentByID(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	list, err := s.Conversations.List(ctx, state.ByID, id)
	if err != nil {
		return false, err
	}
	return len(list) == 0, nil
}
