// Package domain holds the overview module's rules over plain data: how
// Deployments and their pods become workloads, how adapters are summarised and
// which conditions count as problems.
//
// Nothing here asserts health of its own. Every problem row quotes a condition a
// reconciler wrote or a state the kubelet reported.
package domain

import (
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/contract"
)

// Workloads joins Deployments with their pods so a rollout that is "1 desired,
// 0 ready" carries the kubelet's reason rather than just a number.
func Workloads(deployments, pods []*kernel.Object) []contract.WorkloadInfo {
	podsByName := map[string][]*kernel.Object{}
	for _, p := range pods {
		podsByName[p.Metadata.Name] = append(podsByName[p.Metadata.Name], p)
	}
	out := []contract.WorkloadInfo{} //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, d := range deployments {
		out = append(out, workloadOf(d, podsByName))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func workloadOf(d *kernel.Object, podsByName map[string][]*kernel.Object) contract.WorkloadInfo {
	spec := kernel.Decode[kernel.DeploySpecView](d.Spec)
	status := kernel.Decode[kernel.DeployStatusView](d.Status)
	info := contract.WorkloadInfo{Name: d.Metadata.Name, Ready: status.ReadyReplicas}
	if spec.Replicas != nil {
		info.Desired = *spec.Replicas
	}
	if len(spec.Template.Spec.Containers) > 0 {
		info.Image = spec.Template.Spec.Containers[0].Image
	}
	// pods are named <deployment>-<replicaset hash>-<suffix>; prefix match is
	// enough here because these are all chart-owned names in one namespace
	for name, pods := range podsByName {
		if !strings.HasPrefix(name, d.Metadata.Name+"-") {
			continue
		}
		for _, p := range pods {
			foldPod(&info, kernel.Decode[kernel.PodStatusView](p.Status))
		}
	}
	return info
}

func foldPod(info *contract.WorkloadInfo, ps kernel.PodStatusView) {
	for _, cs := range ps.ContainerStatuses {
		info.Restarts += cs.RestartCount
		if info.Digest == "" && cs.ImageID != "" {
			info.Digest = cs.ImageID
		}
	}
	if reason := kernel.PodProblem(ps); reason != "" && info.Problem == "" {
		info.Problem = reason
	}
}

// Runtimes lists each AgentRuntime's image, the version an agent actually runs.
func Runtimes(runtimes []*kernel.Object) []contract.RuntimeInfo {
	out := []contract.RuntimeInfo{} //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, rt := range runtimes {
		out = append(out, contract.RuntimeInfo{Name: rt.Metadata.Name, Image: kernel.Decode[kernel.RuntimeSpec](rt.Spec).Image})
	}
	return out
}

// AdapterSet is the adapters of one kind and what they may serve.
type AdapterSet struct {
	Kind     string
	Adapters []*kernel.Object
	// Served are the objects an adapter of this kind serves (Channels or
	// SignalSources), counted per adapter name.
	Served []*kernel.Object
}

// Adapters summarises every adapter CR, either kind.
func Adapters(sets ...AdapterSet) []contract.AdapterInfo {
	out := []contract.AdapterInfo{}
	for _, set := range sets {
		for _, obj := range set.Adapters {
			out = append(out, adapterOf(set, obj))
		}
	}
	return out
}

func adapterOf(set AdapterSet, obj *kernel.Object) contract.AdapterInfo {
	spec := kernel.Decode[kernel.AdapterSpec](obj.Spec)
	h, reason, _ := kernel.HealthOf(obj)
	info := contract.AdapterInfo{Kind: set.Kind, Name: obj.Metadata.Name, Image: spec.Image, Health: h, Reason: reason}
	if spec.ServedBy != nil {
		info.ServedBy = spec.ServedBy.Kind + "/" + spec.ServedBy.Name
	}
	for _, s := range set.Served {
		if kernel.Decode[kernel.ServedSpec](s.Spec).Adapter == obj.Metadata.Name {
			info.Serves++
		}
	}
	return info
}

// Inventory is what the problem rollup reads, by kind.
type Inventory struct {
	// Configurable are the objects of every configurable kind, keyed by kind.
	Configurable map[string][]*kernel.Object
	// Kinds fixes the order the configurable kinds are read in.
	Kinds []string
	Pods  []*kernel.Object
	// Derived are cross-object findings another module derived.
	Derived []contract.Problem
}

// Problems collects every non-True condition across every kind, plus pod
// failures and the derived findings, each labelled with where it came from.
//
// HIDDEN CLASSES STILL COUNT. This is built from the whole inventory, never from
// whatever a topology view is displaying, so a display filter can never conceal
// a broken component from the rollup.
func Problems(inv Inventory) []contract.Problem {
	var out []contract.Problem
	for _, kind := range inv.Kinds {
		for _, obj := range inv.Configurable[kind] {
			out = append(out, reported(kind, obj)...)
		}
	}
	for _, p := range inv.Pods {
		if reason := kernel.PodProblem(kernel.Decode[kernel.PodStatusView](p.Status)); reason != "" {
			out = append(out, contract.Problem{
				Kind: kernel.KindPods, Name: p.Metadata.Name, Type: "PodHealth",
				Reason: reason, Source: contract.SourcePod,
			})
		}
	}
	out = append(out, inv.Derived...)
	sortNewestFirst(out)
	return out
}

func reported(kind string, obj *kernel.Object) []contract.Problem {
	var out []contract.Problem
	for _, c := range obj.Conditions() {
		if c.Status == "True" {
			continue
		}
		out = append(out, contract.Problem{
			Kind: kind, Name: obj.Metadata.Name, Type: c.Type,
			Reason: c.Reason, Message: c.Message, Since: c.LastTransitionTime,
			Source: contract.SourceReported,
		})
	}
	return out
}

func sortNewestFirst(out []contract.Problem) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Since != out[j].Since {
			return out[i].Since > out[j].Since // newest first
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
}
