package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/selfexclude"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/sleep"
)

// The object cache: a trimmed, read-only list/watch view of pods, replicasets
// and nodes. It exists to answer four questions the Events stream cannot:
//
//	workload    which controller owns this pod (Pod -> ReplicaSet -> Deployment)
//	health      is this object still unhealthy at the end of a dwell window
//	ownership   is this object agent-ops' own machinery
//	draining    is the node this object runs on being taken out of service
//
// It caches FIELDS, not objects: a large cluster's pod list is mostly spec, and
// none of it is needed here. Whole-object caching is what makes an informer
// expensive, and this adapter has no reason to pay that.
//
// Replicasets are cached for the SECOND owner hop only, so nothing but their
// owner references and identity is kept. Nodes are cached for drain awareness
// only, so nothing but `spec.unschedulable` and taints is kept — no status, no
// conditions: see drain.go for why conditions are deliberately never read here.

// ownerRef is the slice of ownerReferences that matters: who controls this.
type ownerRef struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Controller *bool  `json:"controller,omitempty"`
}

// objectInfo is everything the cache keeps about one object.
type objectInfo struct {
	Kind      string
	Namespace string
	Name      string
	Labels    map[string]string
	Owner     *ownerRef
	Node      string

	// health, meaningful for pods only
	Phase          string
	Ready          bool
	WaitingReasons []string

	// drain state, meaningful for nodes only — see drain.go.
	Unschedulable bool
	Taints        []nodeTaint
}

// podObject is the subset of a core/v1 Pod that is decoded. Anything absent
// here is never read, never allocated, and never held.
type podObject struct {
	Metadata struct {
		Name            string            `json:"name"`
		Namespace       string            `json:"namespace"`
		Labels          map[string]string `json:"labels"`
		OwnerReferences []ownerRef        `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		NodeName string `json:"nodeName"`
	} `json:"spec"`
	Status struct {
		Phase      string `json:"phase"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		ContainerStatuses []struct {
			State struct {
				Waiting *struct {
					Reason string `json:"reason"`
				} `json:"waiting"`
			} `json:"state"`
		} `json:"containerStatuses"`
		InitContainerStatuses []struct {
			State struct {
				Waiting *struct {
					Reason string `json:"reason"`
				} `json:"waiting"`
			} `json:"state"`
		} `json:"initContainerStatuses"`
	} `json:"status"`
}

func (p *podObject) info() *objectInfo {
	oi := &objectInfo{
		Kind:      "Pod",
		Namespace: p.Metadata.Namespace,
		Name:      p.Metadata.Name,
		Labels:    p.Metadata.Labels,
		Owner:     controllerOf(p.Metadata.OwnerReferences),
		Node:      p.Spec.NodeName,
		Phase:     p.Status.Phase,
	}
	for _, c := range p.Status.Conditions {
		if c.Type == "Ready" {
			oi.Ready = c.Status == "True"
		}
	}
	for _, cs := range p.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			oi.WaitingReasons = append(oi.WaitingReasons, cs.State.Waiting.Reason)
		}
	}
	for _, cs := range p.Status.InitContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			oi.WaitingReasons = append(oi.WaitingReasons, cs.State.Waiting.Reason)
		}
	}
	return oi
}

// replicaSetObject is the second owner hop and nothing more.
type replicaSetObject struct {
	Metadata struct {
		Name            string            `json:"name"`
		Namespace       string            `json:"namespace"`
		Labels          map[string]string `json:"labels"`
		OwnerReferences []ownerRef        `json:"ownerReferences"`
	} `json:"metadata"`
}

func (r *replicaSetObject) info() *objectInfo {
	return &objectInfo{
		Kind:      "ReplicaSet",
		Namespace: r.Metadata.Namespace,
		Name:      r.Metadata.Name,
		Labels:    r.Metadata.Labels,
		Owner:     controllerOf(r.Metadata.OwnerReferences),
	}
}

// nodeObject is the subset of a core/v1 Node this adapter reads: enough to
// decide whether it is DRAINING, and nothing about its status. Conditions are
// what the drain predicate deliberately ignores (see drain.go), so they are
// never decoded here at all.
type nodeObject struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool        `json:"unschedulable"`
		Taints        []nodeTaint `json:"taints"`
	} `json:"spec"`
}

func (n *nodeObject) info() *objectInfo {
	return &objectInfo{
		Kind: "Node",
		Name: n.Metadata.Name,
		// A Node event's own involved object IS the node, so recording it here
		// too lets every caller read "which node is this about" the same way
		// for a Pod-kind event and a Node-kind event alike: enrichment.Node.
		Node:          n.Metadata.Name,
		Unschedulable: n.Spec.Unschedulable,
		Taints:        n.Spec.Taints,
	}
}

// controllerOf returns the CONTROLLING owner reference. A pod may carry several
// ownerReferences; only the controller determines the workload.
func controllerOf(refs []ownerRef) *ownerRef {
	for i := range refs {
		if refs[i].Controller != nil && *refs[i].Controller {
			r := refs[i]
			return &r
		}
	}
	return nil
}

// objectCache holds the trimmed view, keyed "namespace/Kind/name".
type objectCache struct {
	mu      sync.RWMutex
	objects map[string]*objectInfo
	// listed records which (kind, scope) pairs have completed at least one
	// list, keyed listedKey. Before that, "unknown" means "not loaded yet",
	// which callers must not read as "does not exist".
	//
	// Per kind AND scope, never one flag: three watchers per scope fill one
	// cache, and the small node list landing first must not make a pod list
	// that has not landed — or keeps failing — read as "every pod is gone".
	listed map[string]bool
}

func newObjectCache() *objectCache {
	return &objectCache{objects: map[string]*objectInfo{}, listed: map[string]bool{}}
}

// clusterScoped reports whether a kind has no namespace. A cluster-scoped
// object is keyed under the empty namespace whatever namespace a caller
// passes: a Node event's own namespace is "default", and an owner hop carries
// the referring pod's namespace, but neither is where a Node lives.
func clusterScoped(kind string) bool {
	return kind == "Node"
}

func cacheKey(namespace, kind, name string) string {
	if clusterScoped(kind) {
		namespace = ""
	}
	return namespace + "/" + kind + "/" + name
}

func listedKey(kind, scope string) string {
	return kind + "@" + scope
}

func (c *objectCache) put(oi *objectInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.objects[cacheKey(oi.Namespace, oi.Kind, oi.Name)] = oi
}

func (c *objectCache) drop(namespace, kind, name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.objects, cacheKey(namespace, kind, name))
}

// markListed records that one watcher's list of kind in scope has landed.
func (c *objectCache) markListed(kind, scope string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listed[listedKey(kind, scope)] = true
}

// canSpeak reports whether a list covering this kind in this namespace has
// landed: the cluster-wide scope, or the namespace's own. Called with mu held.
func (c *objectCache) canSpeak(namespace, kind string) bool {
	if c.listed[listedKey(kind, "")] {
		return true
	}
	return !clusterScoped(kind) && c.listed[listedKey(kind, namespace)]
}

// Get returns the cached object, and whether the cache can speak to it at all.
// The second return is false until a list covering that kind in that
// namespace completes, so an unlisted kind or scope never reports an object as
// absent. An untracked kind is never listed, so it is never known either.
func (c *objectCache) Get(namespace, kind, name string) (*objectInfo, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.canSpeak(namespace, kind) {
		return nil, false
	}
	oi, ok := c.objects[cacheKey(namespace, kind, name)]
	if !ok {
		// Listed and absent IS an answer: the object is gone.
		return nil, true
	}
	return oi, true
}

// tracks reports whether this cache holds the given kind at all.
func (c *objectCache) tracks(kind string) bool {
	return kind == "Pod" || kind == "ReplicaSet" || kind == "Node"
}

// NodeDraining reports whether a node is currently draining, and whether the
// cache can answer at all. An unsynced cache, or a node access grant that was
// never made, both answer false,false — which callers must read as "not
// suppressed", never as "not draining": failing toward REPORTING is the safe
// direction here, exactly as an unknown object's node is never suppressed.
func (c *objectCache) NodeDraining(name string) (draining bool, known bool) {
	oi, known := c.Get("", "Node", name)
	if !known {
		return false, false
	}
	if oi == nil {
		return false, true // the node is gone, which is a definite "not draining"
	}
	return nodeDraining(oi.Unschedulable, oi.Taints), true
}

// OwnedByAgentOps implements self-exclusion mechanism 2: an agent-ops label on
// the object, or an owner chain reaching a Conversation.
func (c *objectCache) OwnedByAgentOps(namespace, kind, name string) (bool, bool) {
	oi, known := c.Get(namespace, kind, name)
	if !known {
		return false, false
	}
	if oi == nil {
		return false, true // synced and absent: nothing to be owned
	}
	if selfexclude.OwnedLabels(oi.Labels) {
		return true, true
	}
	// Walk the controller chain. A runtime pod's controller IS the Conversation
	// CR, which is not a kind this cache tracks — so the check is on the owner
	// REFERENCE, which needs no lookup.
	for hop, cur := 0, oi; hop < 3 && cur != nil && cur.Owner != nil; hop++ {
		if cur.Owner.Kind == "Conversation" {
			return true, true
		}
		next, ok := c.Get(cur.Namespace, cur.Owner.Kind, cur.Owner.Name)
		if !ok || next == nil {
			break
		}
		if selfexclude.OwnedLabels(next.Labels) {
			return true, true
		}
		cur = next
	}
	return false, true
}

// Workload resolves the controller that owns an object, following the chain to
// its top (Pod -> ReplicaSet -> Deployment). An object with no controller is
// its own workload.
//
// Resolution is by OWNER REFERENCE only. Deriving a workload by stripping
// segments off a pod name breaks on StatefulSets (app-0), DaemonSets
// (app-xk2p9), bare pods, and any name whose own segments look like a hash —
// so it is not done here, at any point, for any kind.
func (c *objectCache) Workload(namespace, kind, name string) (string, string, bool) {
	oi, known := c.Get(namespace, kind, name)
	if !known || oi == nil {
		return "", "", false
	}
	curKind, curName, owner := oi.Kind, oi.Name, oi.Owner
	for hop := 0; hop < 3 && owner != nil; hop++ {
		curKind, curName = owner.Kind, owner.Name
		next, ok := c.Get(namespace, owner.Kind, owner.Name)
		if !ok || next == nil {
			break // top of the chain we can see
		}
		owner = next.Owner
	}
	return curKind, curName, true
}

// Settled reports whether Workload's answer for this object is final: the
// object is in the cache and its owner chain ends at an object with no
// controller, at a controller kind this cache does not track (Deployment,
// StatefulSet, DaemonSet, Job, a Conversation), or at a Node. It is false
// while the object itself, or any tracked hop of its chain, is still missing —
// the cache has not caught up, and Workload would answer with a per-object or
// half-walked key.
//
// A Node owner — a static pod's mirror — ends the chain without a lookup: a
// Node carries no controller, so Workload names it whether or not the node
// cache can answer, and a namespaced install never lists nodes at all.
func (c *objectCache) Settled(namespace, kind, name string) bool {
	oi, known := c.Get(namespace, kind, name)
	if !known || oi == nil {
		return false
	}
	for hop := 0; hop < 3 && oi.Owner != nil; hop++ {
		if !c.tracks(oi.Owner.Kind) || clusterScoped(oi.Owner.Kind) {
			return true
		}
		next, ok := c.Get(namespace, oi.Owner.Kind, oi.Owner.Name)
		if !ok || next == nil {
			return false
		}
		oi = next
	}
	return true
}

// ---- the watcher ------------------------------------------------------------

// cacheWatcher keeps an objectCache current for one resource in one scope.
type cacheWatcher struct {
	kube  *Kube
	cache *objectCache
	// kind is the object kind stored ("Pod", "ReplicaSet", "Node"), and the
	// kind a landed list is recorded under (markListed).
	kind string
	// pathFor builds the collection path for a namespace scope.
	pathFor func(namespace string) string
	// decode turns one raw object into cache form.
	decode func(json.RawMessage) (*objectInfo, error)
	// onError reports a terminal permission failure, which must be named
	// rather than retried silently.
	onError func(error)
}

func podsPath(namespace string) string {
	if namespace == "" {
		return "/api/v1/pods"
	}
	return "/api/v1/namespaces/" + url.PathEscape(namespace) + "/pods"
}

func replicaSetsPath(namespace string) string {
	if namespace == "" {
		return "/apis/apps/v1/replicasets"
	}
	return "/apis/apps/v1/namespaces/" + url.PathEscape(namespace) + "/replicasets"
}

// nodesPath ignores its argument: nodes are CLUSTER-scoped, so there is no
// namespaced form. It takes one for the same signature as podsPath and
// replicaSetsPath, which is what lets cacheWatcher stay generic over all three.
func nodesPath(string) string {
	return "/api/v1/nodes"
}

func decodePod(raw json.RawMessage) (*objectInfo, error) {
	var p podObject
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return p.info(), nil
}

func decodeReplicaSet(raw json.RawMessage) (*objectInfo, error) {
	var r replicaSetObject
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return r.info(), nil
}

func decodeNode(raw json.RawMessage) (*objectInfo, error) {
	var n nodeObject
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, err
	}
	return n.info(), nil
}

// list fills the cache from one list of the scope and returns its
// resourceVersion for the watch that follows.
func (w *cacheWatcher) list(ctx context.Context, scope string) (string, error) {
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	rv, err := w.kube.ListInto(ctx, w.pathFor(scope), &list)
	if err != nil {
		return "", err
	}
	for _, raw := range list.Items {
		if oi, err := w.decode(raw); err == nil {
			w.cache.put(oi)
		}
	}
	w.cache.markListed(w.kind, scope)
	return rv, nil
}

// applyFrame folds one watch frame into the cache.
func (w *cacheWatcher) applyFrame(frameType string, obj json.RawMessage) {
	oi, err := w.decode(obj)
	if err != nil {
		return
	}
	if frameType == "DELETED" {
		w.cache.drop(oi.Namespace, oi.Kind, oi.Name)
		return
	}
	w.cache.put(oi)
}

// run keeps one scope current: list, then watch, relisting on expiry. It
// mirrors watchScope's shape deliberately — same relist contract, same
// cancellation semantics.
func (w *cacheWatcher) run(ctx context.Context, scope string) {
	for ctx.Err() == nil {
		rv, err := w.list(ctx, scope)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if IsForbidden(err) && w.onError != nil {
				// Not retryable by waiting: the grant is external and absent.
				w.onError(err)
			}
			sleep.Ctx(ctx, relistBackoff)
			continue
		}

		err = w.kube.WatchFrames(ctx, w.pathFor(scope), rv, w.applyFrame)
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, ErrWatchExpired):
			// expected: relist immediately, no backoff
		case err != nil:
			sleep.Ctx(ctx, relistBackoff)
		}
	}
}
