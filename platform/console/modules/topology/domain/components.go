package domain

import (
	"net/url"
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

// Names the manager and the chart give things, each the one place it is
// spelled on this side.
const (
	managerDeployment      = "agentops-manager"
	housekeepingCronJob    = "agentops-housekeeping"
	channelAdapterPrefix   = "agentops-adapter-"
	consoleBackendWorkload = "agentops-console-backend"
	productComponentLabel  = "app.kubernetes.io/name"
	consoleComponent       = "agentops-console"
	signalAdapterPrefix    = "agentops-signal-"
	gatewayPrefix          = "agentops-gateway-"
	runtimePodAppLabel     = "app.kubernetes.io/name"
	runtimePodAppValue     = "agentops-runtime"
	runtimePodConversation = "agentops.dev/conversation"
	runtimeWorkerContainer = "worker"
	contextSyncImageEnv    = "CONTEXT_SYNC_IMAGE"
	egressProxyImageEnv    = "EGRESS_PROXY_IMAGE"
)

type cronJobSpecView struct {
	JobTemplate struct {
		Spec struct {
			Template struct {
				Spec kernel.PodSpecView `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	} `json:"jobTemplate"`
}

type mcpConfigSpecView struct {
	Servers map[string]struct {
		URL string `json:"url,omitempty"`
	} `json:"servers,omitempty"`
}

func componentID(role, name string) string { return role + "/" + name }

type componentSet struct {
	byID  map[string]*contract.Component
	edges []contract.Edge
}

func (s *componentSet) ensure(role, name string) *contract.Component {
	id := componentID(role, name)
	if c := s.byID[id]; c != nil {
		return c
	}
	c := &contract.Component{ID: id, Role: role, Name: name, Health: kernel.HealthNone}
	s.byID[id] = c
	return c
}

func implement(c *contract.Component, id string) {
	for _, have := range c.Implements {
		if have == id {
			return
		}
	}
	c.Implements = append(c.Implements, id)
}

// buildComponents derives the Components and Infrastructure facts.
func buildComponents(c Objects, t *contract.Topology) {
	set := &componentSet{byID: map[string]*contract.Component{}}
	workloads := map[string]string{} // "<kind>/<name>" -> component id

	manager := set.ensure(contract.RoleManager, contract.RoleManager)
	if d := c.Get(kernel.KindDeployments, managerDeployment); d != nil {
		manager.Workload = nodeID(kernel.KindDeployments, managerDeployment)
		manager.Image = firstImage(kernel.Decode[kernel.DeploySpecView](d.Spec).Template.Spec)
		workloads[manager.Workload] = manager.ID
		addSidecars(set, kernel.Decode[kernel.DeploySpecView](d.Spec).Template.Spec)
	}

	addAdapters(c, set, workloads)
	addRuntimeImages(c, set)
	addMCPServers(c, set, workloads)
	addRepositories(c, set)

	for _, d := range c.List(kernel.KindDeployments) {
		key := nodeID(kernel.KindDeployments, d.Metadata.Name)
		if _, claimed := workloads[key]; claimed {
			continue
		}
		role, name := contract.RoleWorkload, d.Metadata.Name
		if g, ok := strings.CutPrefix(d.Metadata.Name, gatewayPrefix); ok && g != "" {
			role, name = contract.RoleGateway, g
		}
		comp := set.ensure(role, name)
		comp.Workload, comp.Image = key, firstImage(kernel.Decode[kernel.DeploySpecView](d.Spec).Template.Spec)
		workloads[key] = comp.ID
	}
	for _, cj := range c.List(kernel.KindCronJobs) {
		role, name := contract.RoleWorkload, cj.Metadata.Name
		if cj.Metadata.Name == housekeepingCronJob {
			role, name = contract.RoleHousekeeping, contract.RoleHousekeeping
		}
		comp := set.ensure(role, name)
		comp.Workload = nodeID(kernel.KindCronJobs, cj.Metadata.Name)
		comp.Image = firstImage(kernel.Decode[cronJobSpecView](cj.Spec).JobTemplate.Spec.Template.Spec)
		workloads[comp.Workload] = comp.ID
	}

	t.Pods = buildPods(c, set, workloads)
	t.Components = set.sorted()
	sortEdges(set.edges)
	t.ComponentEdges = set.edges
	if t.ComponentEdges == nil {
		t.ComponentEdges = []contract.Edge{}
	}
}

func (s *componentSet) sorted() []contract.Component {
	out := make([]contract.Component, 0, len(s.byID))
	for _, c := range s.byID {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func firstImage(spec kernel.PodSpecView) string {
	if len(spec.Containers) == 0 {
		return ""
	}
	return spec.Containers[0].Image
}

// addSidecars reads the sidecar images the manager puts into runtime pods
// from its own environment, so they are components before any pod runs.
func addSidecars(set *componentSet, spec kernel.PodSpecView) {
	for _, ctr := range spec.Containers {
		for _, e := range ctr.Env {
			switch {
			case e.Name == contextSyncImageEnv && e.Value != "":
				set.ensure(contract.RoleContextSync, contract.RoleContextSync).Image = e.Value
			case e.Name == egressProxyImageEnv && e.Value != "":
				set.ensure(contract.RoleEgressProxy, contract.RoleEgressProxy).Image = e.Value
			}
		}
	}
}

// workloadName is the Deployment an adapter CR runs as: the prefix and the CR's
// name, except the console, which the chart labels and the manager gives the
// fixed name its frontend proxies to.
func workloadName(obj *kernel.Object, prefix string) string {
	if obj.Metadata.Labels[productComponentLabel] == consoleComponent {
		return consoleBackendWorkload
	}
	return prefix + obj.Metadata.Name
}

// addAdapters makes each adapter CR a component, with its workload, and each
// declared external a component joined to it.
func addAdapters(c Objects, set *componentSet, workloads map[string]string) { //nolint:cyclop,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, kind := range []string{kernel.KindChannelAdapters, kernel.KindSignalAdapters} {
		role, prefix := contract.RoleChannelAdapter, channelAdapterPrefix
		if kind == kernel.KindSignalAdapters {
			role, prefix = contract.RoleSignalAdapter, signalAdapterPrefix
		}
		for _, obj := range c.List(kind) {
			spec := kernel.Decode[kernel.AdapterSpec](obj.Spec)
			comp := set.ensure(role, obj.Metadata.Name)
			comp.Health, comp.Reason, comp.Message = kernel.HealthOf(obj)
			comp.Image, comp.Bundle = spec.Image, bundleOf(obj)
			implement(comp, nodeID(kind, obj.Metadata.Name))
			if spec.ServedBy != nil && spec.ServedBy.Name != "" {
				comp.ServedBy = componentID(contract.RoleChannelAdapter, spec.ServedBy.Name)
			} else if name := workloadName(obj, prefix); c.Get(kernel.KindDeployments, name) != nil {
				comp.Workload = nodeID(kernel.KindDeployments, name)
				workloads[comp.Workload] = comp.ID
			}
			for _, ext := range spec.Externals {
				if ext.Name == "" {
					continue
				}
				e := set.ensure(contract.RoleExternal, ext.Name)
				if e.ExternalKind == "" {
					e.ExternalKind = ext.Kind
				}
				// A sender pushes to the adapter. Everything else is called by it.
				edge := contract.Edge{From: comp.ID, To: e.ID, Kind: "calls"}
				if ext.Kind == "sender" {
					edge = contract.Edge{From: e.ID, To: comp.ID, Kind: "sends"}
				}
				set.edges = append(set.edges, edge)
			}
		}
	}
}

// addRuntimeImages makes each declared runtime's image a component. Two
// runtimes on one image are one component implementing both.
func addRuntimeImages(c Objects, set *componentSet) {
	for _, rt := range c.List(kernel.KindAgentRuntimes) {
		image := kernel.Decode[kernel.RuntimeSpec](rt.Spec).Image
		if image == "" {
			continue
		}
		comp := set.ensure(contract.RoleRuntimeImage, image)
		comp.Image = image
		comp.Harness, comp.Vendor = runtimeFacts(image)
		implement(comp, nodeID(kernel.KindAgentRuntimes, rt.Metadata.Name))
	}
}

// addMCPServers makes each server an MCPConfig names a component, named by
// its key — the name a tool call's hop carries. A server whose URL host is a
// Deployment in this namespace runs as that Deployment.
func addMCPServers(c Objects, set *componentSet, workloads map[string]string) { //nolint:gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, cfg := range c.List(kernel.KindMCPConfigs) {
		for key, srv := range kernel.Decode[mcpConfigSpecView](cfg.Spec).Servers {
			comp := set.ensure(contract.RoleMCPServer, key)
			implement(comp, nodeID(kernel.KindMCPConfigs, cfg.Metadata.Name))
			if comp.URL == "" {
				comp.URL = srv.URL
			}
			if host := serviceOf(srv.URL); host != "" && comp.Workload == "" {
				if d := c.Get(kernel.KindDeployments, host); d != nil {
					comp.Workload = nodeID(kernel.KindDeployments, host)
					comp.Image = firstImage(kernel.Decode[kernel.DeploySpecView](d.Spec).Template.Spec)
					workloads[comp.Workload] = comp.ID
				}
			}
		}
	}
}

// serviceOf is the in-cluster service a URL names: the first label of its
// host. `http://agentops-mcp-k8s.agent-ops.svc:8080/mcp` names
// `agentops-mcp-k8s`.
func serviceOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host, _, _ := strings.Cut(u.Hostname(), ".")
	return host
}

func addRepositories(c Objects, set *componentSet) {
	for _, p := range c.List(kernel.KindAgentProfiles) {
		repo := kernel.Decode[kernel.ProfileSpec](p.Spec).Repository
		if repo == nil || repo.URL == "" {
			continue
		}
		comp := set.ensure(contract.RoleRepository, repo.URL)
		comp.URL = repo.URL
		implement(comp, nodeID(kernel.KindAgentProfiles, p.Metadata.Name))
	}
}

// buildPods reads every pod and joins it to the component it runs. A runtime
// pod runs the image of its worker container, and its sidecars are counted
// on their own components.
func buildPods(c Objects, set *componentSet, workloads map[string]string) []contract.Pod { //nolint:cyclop,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	pipelines := c.List(kernel.KindPipelines)
	out := []contract.Pod{} //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, obj := range c.List(kernel.KindPods) {
		spec := kernel.Decode[kernel.PodSpecView](obj.Spec)
		status := kernel.Decode[kernel.PodStatusView](obj.Status)
		pod := contract.Pod{
			ID: nodeID(kernel.KindPods, obj.Metadata.Name), Name: obj.Metadata.Name,
			ClusterNode: spec.NodeName, Phase: status.Phase,
			Health: kernel.PodHealth(obj), Reason: kernel.PodProblem(status), Containers: []contract.Container{},
		}
		runtimePod := obj.Metadata.Labels[runtimePodAppLabel] == runtimePodAppValue
		live := status.Phase != "Succeeded" && status.Phase != "Failed"
		for _, ctr := range spec.Containers {
			cont := contract.Container{Name: ctr.Name, Image: ctr.Image}
			for _, cs := range status.ContainerStatuses {
				if cs.Name == ctr.Name {
					cont.Ready, cont.Restarts = cs.Ready, cs.RestartCount
				}
			}
			if runtimePod { //nolint:nestif // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
				cont.Role = runtimeContainerRole(ctr.Name)
				if comp := runtimeContainerComponent(set, cont); comp != nil {
					if cont.Role == contract.RoleRuntimeImage {
						pod.Component = comp.ID
					}
					if live {
						comp.Count++
					}
				}
			}
			pod.Containers = append(pod.Containers, cont)
		}
		if runtimePod { //nolint:nestif // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
			if conv := obj.Metadata.Labels[runtimePodConversation]; conv != "" {
				pod.Conversation = conv
				if o := c.Get(kernel.KindConversations, conv); o != nil {
					pod.Pipeline = kernel.AttributePipeline(o, pipelines)
				}
			}
		} else if id := ownerComponent(obj.Metadata.Name, workloads); id != "" {
			pod.Component = id
			if comp := set.byID[id]; comp != nil && live {
				comp.Count++
			}
		}
		out = append(out, pod)
	}
	return out
}

func runtimeContainerRole(name string) string {
	switch name {
	case runtimeWorkerContainer:
		return contract.RoleRuntimeImage
	case contract.RoleContextSync:
		return contract.RoleContextSync
	case contract.RoleEgressProxy:
		return contract.RoleEgressProxy
	}
	return ""
}

func runtimeContainerComponent(set *componentSet, cont contract.Container) *contract.Component {
	switch cont.Role {
	case contract.RoleRuntimeImage:
		if cont.Image == "" {
			return nil
		}
		comp := set.ensure(contract.RoleRuntimeImage, cont.Image)
		comp.Image = cont.Image
		if comp.Harness == "" {
			comp.Harness, comp.Vendor = runtimeFacts(cont.Image)
		}
		return comp
	case contract.RoleContextSync, contract.RoleEgressProxy:
		comp := set.ensure(cont.Role, cont.Role)
		if comp.Image == "" {
			comp.Image = cont.Image
		}
		return comp
	}
	return nil
}

// ownerComponent finds the workload a pod belongs to by its generated name —
// `<deployment>-<hash>-<suffix>` or `<cronjob>-<hash>-<suffix>`. The LONGEST
// matching workload wins, so `agentops-mcp-k8s-admin-…` is never credited to
// `agentops-mcp-k8s`.
func ownerComponent(pod string, workloads map[string]string) string {
	best, id := "", ""
	for key, comp := range workloads {
		_, name, _ := strings.Cut(key, "/")
		if strings.HasPrefix(pod, name+"-") && len(name) > len(best) {
			best, id = name, comp
		}
	}
	return id
}

// addObservedComponents adds the components only a hop names: a model is
// known by the calls made to it, and nothing declares one ahead of time.
func addObservedComponents(t *contract.Topology, stats []kernel.EdgeStat) {
	have := map[string]bool{}
	for _, c := range t.Components { //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		have[c.ID] = true
	}
	for _, s := range stats { //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		for _, ref := range []kernel.NodeRef{s.From, s.To} {
			switch ref.Kind {
			case contract.RoleModel, contract.RoleMCPServer, contract.RoleRuntimeImage, contract.RoleExternal:
			default:
				continue
			}
			id := componentID(ref.Kind, ref.Name)
			if ref.Name == "" || have[id] {
				continue
			}
			have[id] = true
			t.Components = append(t.Components, contract.Component{ID: id, Role: ref.Kind, Name: ref.Name, Health: kernel.HealthNone})
		}
	}
	sort.Slice(t.Components, func(i, j int) bool { return t.Components[i].ID < t.Components[j].ID })
}
