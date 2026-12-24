package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
)

// The configuration surface: every agentops.dev CR, listable and inspectable,
// plus the cross-object checks that currently require assembling seven kinds by
// hand.
//
// Read-only, and that is a design position rather than a missing feature.
// Pipelines are THE wiring, the wiring is GitOps-managed, and a console that
// edits them competes with helmfile. There is no write path to the Kubernetes
// API anywhere in this module.
//
// FINDINGS ARE MARKED BY SOURCE. A condition a reconciler wrote and a
// cross-reference the console derived carry different authority; presenting
// them identically would let the console appear to speak for the cluster.

// Finding is one cross-object problem the console derived itself.
type Finding struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Check   string `json:"check"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Ref names the object that failed to resolve, when there is one.
	Ref string `json:"ref,omitempty"`
}

// Cross-object check names.
const (
	CheckDanglingRef     = "DanglingRef"
	CheckUnclaimedSource = "UnclaimedSource"
	CheckUnservedChannel = "UnservedChannel"
	CheckProfileRuntime  = "ProfileWithoutRuntime"
	CheckConfigSchema    = "ConfigSchemaViolation"
)

// findings runs every cross-object check over the cache.
//
// These are ADVISORY. Where a reconciler already reports the same thing as a
// condition, the condition wins and appears as a `reported` problem; these exist
// for the relationships no single reconciler owns.
func (a *API) findings() []Finding {
	var out []Finding
	exists := func(kind, name string) bool { return a.cache.Get(kind, name) != nil }

	for _, p := range a.cache.List(kindPipelines) {
		spec := decodeSpec[pipelineSpec](p.Spec)
		check := func(kind, name string) {
			if name == "" || exists(kind, name) {
				return
			}
			out = append(out, Finding{
				Kind: kindPipelines, Name: p.Metadata.Name, Check: CheckDanglingRef,
				Reason: "MissingReference", Ref: Singular[kind] + "/" + name,
				Message: "references " + Singular[kind] + " " + name + ", which does not exist",
			})
		}
		check(kindAgentProfiles, spec.ProfileRef.Name)
		for _, ref := range spec.SignalSourceRefs {
			check(kindSignalSources, ref.Name)
		}
		for _, ref := range spec.ChannelRefs {
			check(kindChannels, ref.Name)
		}
		if spec.Toolsets != nil {
			for _, ref := range spec.Toolsets.Refs {
				check(kindMCPToolsets, ref.Name)
			}
		}
		if spec.MCPConfigs != nil {
			for _, ref := range spec.MCPConfigs.Refs {
				check(kindMCPConfigs, ref.Name)
			}
		}
	}

	// An unclaimed source silently DROPS signals. The reconciler reports it on
	// the Wired condition, so this finding exists only when that condition has
	// not been written yet — otherwise the same problem would be listed twice.
	claimed := a.claimedSources()
	for _, s := range a.cache.List(kindSignalSources) {
		if claimed[s.Metadata.Name] || s.Condition("Wired") != nil {
			continue
		}
		out = append(out, Finding{
			Kind: kindSignalSources, Name: s.Metadata.Name, Check: CheckUnclaimedSource,
			Reason:  "NoPipelineClaim",
			Message: "no Pipeline references this source — its signals are dropped until one does",
		})
	}

	for _, ch := range a.cache.List(kindChannels) {
		adapter := decodeSpec[servedSpec](ch.Spec).Adapter
		if adapter == "" || exists(kindChannelAdapters, adapter) {
			continue
		}
		out = append(out, Finding{
			Kind: kindChannels, Name: ch.Metadata.Name, Check: CheckUnservedChannel,
			Reason: "NoServingAdapter", Ref: "ChannelAdapter/" + adapter,
			Message: "names adapter " + adapter + ", for which no ChannelAdapter exists",
		})
	}
	for _, src := range a.cache.List(kindSignalSources) {
		adapter := decodeSpec[servedSpec](src.Spec).Adapter
		if adapter == "" || exists(kindSignalAdapters, adapter) {
			continue
		}
		out = append(out, Finding{
			Kind: kindSignalSources, Name: src.Metadata.Name, Check: CheckUnservedChannel,
			Reason: "NoServingAdapter", Ref: "SignalAdapter/" + adapter,
			Message: "names adapter " + adapter + ", for which no SignalAdapter exists",
		})
	}

	// A profile whose runtimeRef resolves to nothing falls back to "default",
	// then to bootstrap config — so this is a warning, not a failure, and says so.
	for _, prof := range a.cache.List(kindAgentProfiles) {
		ref := decodeSpec[profileSpec](prof.Spec).RuntimeRef.Name
		if ref == "" {
			if !exists(kindAgentRuntimes, "default") {
				out = append(out, Finding{
					Kind: kindAgentProfiles, Name: prof.Metadata.Name, Check: CheckProfileRuntime,
					Reason: "NoDefaultRuntime",
					Message: "declares no runtimeRef and no AgentRuntime named \"default\" exists — " +
						"runs fall back to the manager's bootstrap configuration",
				})
			}
			continue
		}
		if !exists(kindAgentRuntimes, ref) {
			out = append(out, Finding{
				Kind: kindAgentProfiles, Name: prof.Metadata.Name, Check: CheckProfileRuntime,
				Reason: "MissingRuntime", Ref: "AgentRuntime/" + ref,
				Message: "runtimeRef names AgentRuntime " + ref + ", which does not exist",
			})
		}
	}

	// configSchema violations are reported by the manager on the served CR's
	// ConfigValid condition (advisory there too). Surfacing them here as a
	// derived finding would duplicate a reported one, so they are collected from
	// the condition instead — this is the one check the console does NOT redo.
	for _, kind := range []string{kindChannels, kindSignalSources} {
		for _, obj := range a.cache.List(kind) {
			if c := obj.Condition("ConfigValid"); c != nil && c.Status == "False" {
				out = append(out, Finding{
					Kind: kind, Name: obj.Metadata.Name, Check: CheckConfigSchema,
					Reason: c.Reason, Message: c.Message,
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// claimedSources names every source SOME Pipeline OR Coordinator claims —
// both kinds may (wiring.md: sources are shareable), so a source only a
// Coordinator claims must not read as unclaimed here.
func (a *API) claimedSources() map[string]bool {
	claimed := map[string]bool{}
	for _, p := range a.cache.List(kindPipelines) {
		for _, ref := range decodeSpec[pipelineSpec](p.Spec).SignalSourceRefs {
			claimed[ref.Name] = true
		}
	}
	for _, co := range a.cache.List(kindCoordinators) {
		for _, ref := range decodeSpec[coordinatorSpec](co.Spec).SignalSourceRefs {
			claimed[ref.Name] = true
		}
	}
	return claimed
}

// InboundRef is one object that references this one — the "used by these 2
// pipelines" answer, which is what tells an operator whether deleting something
// is safe.
type InboundRef struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Field string `json:"field"`
	// Icon is the REFERENCING object's own declared icon, verbatim, so a
	// "used by" chip draws it with no second request (entity-icons, design
	// D-4's second bullet).
	Icon string `json:"icon,omitempty"`
}

// inboundRefs finds everything pointing at (kind, name).
func (a *API) inboundRefs(kind, name string) []InboundRef {
	var out []InboundRef
	add := func(k, n, field, icon string) {
		out = append(out, InboundRef{Kind: k, Name: n, Field: field, Icon: icon})
	}

	for _, p := range a.cache.List(kindPipelines) {
		spec := decodeSpec[pipelineSpec](p.Spec)
		icon := iconOf(p)
		switch kind {
		case kindAgentProfiles:
			if spec.ProfileRef.Name == name {
				add(kindPipelines, p.Metadata.Name, "profileRef", icon)
			}
		case kindSignalSources:
			for _, ref := range spec.SignalSourceRefs {
				if ref.Name == name {
					add(kindPipelines, p.Metadata.Name, "signalSourceRefs", icon)
				}
			}
		case kindChannels:
			for _, ref := range spec.ChannelRefs {
				if ref.Name == name {
					add(kindPipelines, p.Metadata.Name, "channelRefs", icon)
				}
			}
		case kindMCPToolsets:
			if spec.Toolsets != nil {
				for _, ref := range spec.Toolsets.Refs {
					if ref.Name == name {
						add(kindPipelines, p.Metadata.Name, "toolsets.refs", icon)
					}
				}
			}
		case kindMCPConfigs:
			if spec.MCPConfigs != nil {
				for _, ref := range spec.MCPConfigs.Refs {
					if ref.Name == name {
						add(kindPipelines, p.Metadata.Name, "mcpConfigs.refs", icon)
					}
				}
			}
		case kindAgentCapabilities:
			if spec.CapabilityRef != nil && spec.CapabilityRef.Name == name {
				add(kindPipelines, p.Metadata.Name, "capabilityRef", icon)
			}
		}
	}
	for _, co := range a.cache.List(kindCoordinators) {
		spec := decodeSpec[coordinatorSpec](co.Spec)
		icon := iconOf(co)
		switch kind {
		case kindAgentProfiles:
			if spec.AgentRef == nil && spec.ProfileRef.Name == name {
				add(kindCoordinators, co.Metadata.Name, "profileRef", icon)
			}
		case kindSignalSources:
			for _, ref := range spec.SignalSourceRefs {
				if ref.Name == name {
					add(kindCoordinators, co.Metadata.Name, "signalSourceRefs", icon)
				}
			}
		case kindChannels:
			for _, ref := range spec.ChannelRefs {
				if ref.Name == name {
					add(kindCoordinators, co.Metadata.Name, "channelRefs", icon)
				}
			}
		case kindMCPToolsets:
			if spec.AgentRef == nil && spec.Toolsets != nil {
				for _, ref := range spec.Toolsets.Refs {
					if ref.Name == name {
						add(kindCoordinators, co.Metadata.Name, "toolsets.refs", icon)
					}
				}
			}
		case kindMCPConfigs:
			if spec.AgentRef == nil && spec.MCPConfigs != nil {
				for _, ref := range spec.MCPConfigs.Refs {
					if ref.Name == name {
						add(kindCoordinators, co.Metadata.Name, "mcpConfigs.refs", icon)
					}
				}
			}
		case kindAgentCapabilities:
			if spec.AgentRef != nil && spec.AgentRef.Name == name {
				add(kindCoordinators, co.Metadata.Name, "capabilityRef", icon)
			}
			for _, entry := range spec.Agents {
				if entry.CapabilityRef != nil && entry.CapabilityRef.Name == name {
					add(kindCoordinators, co.Metadata.Name, "agents["+entry.Name+"].capabilityRef", icon)
				}
			}
		case kindCoordinators:
			for _, entry := range spec.Agents {
				if entry.CoordinatorRef != nil && entry.CoordinatorRef.Name == name {
					add(kindCoordinators, co.Metadata.Name, "agents["+entry.Name+"].coordinatorRef", icon)
				}
			}
		}
	}
	switch kind {
	case kindChannelAdapters, kindSignalAdapters:
		served := kindChannels
		if kind == kindSignalAdapters {
			served = kindSignalSources
		}
		for _, obj := range a.cache.List(served) {
			if decodeSpec[servedSpec](obj.Spec).Adapter == name {
				add(served, obj.Metadata.Name, "adapter", iconOf(obj))
			}
		}
		if kind == kindChannelAdapters {
			// an externally-served SignalAdapter points AT a ChannelAdapter
			for _, sa := range a.cache.List(kindSignalAdapters) {
				var spec struct {
					ServedBy *struct{ Name string } `json:"servedBy,omitempty"`
				}
				_ = json.Unmarshal(sa.Spec, &spec)
				if spec.ServedBy != nil && spec.ServedBy.Name == name {
					add(kindSignalAdapters, sa.Metadata.Name, "servedBy", iconOf(sa))
				}
			}
		}
	case kindAgentRuntimes:
		for _, prof := range a.cache.List(kindAgentProfiles) {
			if decodeSpec[profileSpec](prof.Spec).RuntimeRef.Name == name {
				add(kindAgentProfiles, prof.Metadata.Name, "runtimeRef", iconOf(prof))
			}
		}
		for _, capObj := range a.cache.List(kindAgentCapabilities) {
			if ref := decodeSpec[agentCapabilitySpec](capObj.Spec).RuntimeRef; ref != nil && ref.Name == name {
				add(kindAgentCapabilities, capObj.Metadata.Name, "runtimeRef", iconOf(capObj))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// KindInfo is one entry of the configuration index.
type KindInfo struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Count  int    `json:"count"`
	Synced bool   `json:"synced"`
}

func (a *API) handleKinds(w http.ResponseWriter, r *http.Request) {
	out := make([]KindInfo, 0, len(ConfigurableKinds))
	for _, k := range ConfigurableKinds {
		out = append(out, KindInfo{Kind: k, Title: Singular[k], Count: len(a.cache.List(k)), Synced: a.cache.Synced(k)})
	}
	writeJSON(w, http.StatusOK, out)
}

// InventoryRow is one CR in a per-kind listing.
type InventoryRow struct {
	Name string `json:"name"`
	// Icon is the object's declared icon reference, verbatim, for every
	// authored kind, so a list draws it beside the name as every other
	// mention of the object does.
	Icon string `json:"icon,omitempty"`
	// UID/Created/Labels/Annotations come along because a list is where an
	// operator scans, and leaving them out sends them to kubectl for facts the
	// watch cache already holds.
	UID         string            `json:"uid,omitempty"`
	Created     string            `json:"created,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Health      Health            `json:"health"`
	Conditions  []Condition       `json:"conditions,omitempty"`
	Summary     string            `json:"summary,omitempty"`
	// Columns are the kind-specific facts a list of THIS kind should show — a
	// Pipeline row is not a Channel row, and a generic table would make both
	// useless.
	Columns map[string]string `json:"columns,omitempty"`
	// Findings counts the console's own cross-object problems for this object,
	// so a list flags what a detail view explains.
	Findings int `json:"findings"`
}

func (a *API) handleInventory(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue(pathKind)
	if !knownKind(kind) {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: "unknown kind " + kind})
		return
	}
	byObject := map[string]int{}
	for _, f := range a.findings() {
		if f.Kind == kind {
			byObject[f.Name]++
		}
	}
	objs := a.cache.List(kind)
	rows := make([]InventoryRow, 0, len(objs))
	for _, o := range objs {
		rows = append(rows, inventoryRow(o, byObject[o.Metadata.Name]))
	}
	writeJSON(w, http.StatusOK, rows)
}

// inventoryRow projects one object into the row a listing shows.
//
// Factored out because the STREAM sends it too: a delta carries the row the
// snapshot would have served, so a browser holding that listing writes it
// straight in. Two implementations of this projection would be two answers to
// "what does this object look like in a list", and the day they disagree is the
// day a live row and a re-fetched row show different things.
func inventoryRow(o *Object, findings int) InventoryRow {
	h, _, _ := health(o)
	return InventoryRow{
		Name: o.Metadata.Name, Icon: iconOf(o), UID: o.Metadata.UID,
		Created: o.Metadata.CreationTimestamp,
		Labels:  o.Metadata.Labels, Annotations: o.Metadata.Annotations,
		Health: h, Conditions: o.Conditions(), Summary: summaryLine(o),
		Columns: kindColumns(o), Findings: findings,
	}
}

// InventoryRowFor is the stream's entry: one object, its own findings counted.
func (a *API) InventoryRowFor(kind string, o *Object) InventoryRow {
	n := 0
	for _, f := range a.findings() {
		if f.Kind == kind && f.Name == o.Metadata.Name {
			n++
		}
	}
	return inventoryRow(o, n)
}

// iconSpec is the one field every authored kind's spec may carry (design
// D-4), decoded the same way regardless of kind. A kind whose spec has no
// `icon` key — Conversation, Signal, which inherit one instead — decodes to
// "", which IS the "send absent as absent" behavior: there is no kind-code
// switch to keep in step as a kind gains the field.
type iconSpec struct {
	Icon string `json:"icon,omitempty"`
}

// iconOf is an object's declared icon reference, verbatim, for ANY kind.
// Empty means the object declares none — the manager-equivalent rule here is
// the console never substitutes the kind default; that is the drawing
// surface's job (entity-icons, design D-4).
func iconOf(o *Object) string {
	return decodeSpec[iconSpec](o.Spec).Icon
}

// entityIcons is the `(kind, name) → icon` map for a surface that holds only
// a name — a conversation row showing its originating Pipeline's icon, a
// signal card showing its SignalSource's — neither of which otherwise fetches
// that object. Keyed by nodeID's own "kind/name" composite, covering every
// authored kind, value the DECLARED icon string verbatim, possibly empty.
func (a *API) entityIcons() map[string]string {
	out := map[string]string{}
	for _, kind := range Kinds {
		for _, o := range a.cache.List(kind) {
			out[nodeID(kind, o.Metadata.Name)] = iconOf(o)
		}
	}
	return out
}

// kindColumns is the per-kind column set. Purpose-built on purpose: a Pipeline
// row shows profile/sources/channels; a Channel row shows adapter and served
// state.
func kindColumns(o *Object) map[string]string {
	cols := map[string]string{}
	switch o.Kind {
	case kindPipelines:
		spec := decodeSpec[pipelineSpec](o.Spec)
		cols["sources"] = joinRefs(spec.SignalSourceRefs)
		cols[kindChannels] = joinRefs(spec.ChannelRefs)
		if spec.CapabilityRef != nil {
			cols["capability"] = spec.CapabilityRef.Name
			break
		}
		cols["profile"] = spec.ProfileRef.Name
		if spec.Toolsets != nil {
			cols["toolsets"] = joinRefs(spec.Toolsets.Refs)
			cols["toolsMode"] = spec.Toolsets.Mode
		}
		if spec.MCPConfigs != nil {
			cols["mcpConfigs"] = joinRefs(spec.MCPConfigs.Refs)
		}
	case kindChannels, kindSignalSources:
		cols["adapter"] = decodeSpec[servedSpec](o.Spec).Adapter
		if c := o.Condition("Served"); c != nil {
			cols["served"] = c.Status
		}
		if c := o.Condition("Wired"); c != nil {
			cols["wired"] = c.Status
		}
	case kindAgentProfiles:
		spec := decodeSpec[profileSpec](o.Spec)
		cols["runtime"] = spec.RuntimeRef.Name
		if spec.Repository != nil {
			cols["repository"] = spec.Repository.URL
		}
	case kindChannelAdapters, kindSignalAdapters:
		var spec struct {
			Image    string `json:"image,omitempty"`
			ServedBy *struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"servedBy,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		cols["image"] = spec.Image
		if spec.ServedBy != nil {
			cols["servedBy"] = spec.ServedBy.Kind + "/" + spec.ServedBy.Name
		}
	case kindAgentRuntimes:
		var spec struct {
			Image string `json:"image,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		cols["image"] = spec.Image
	case kindMCPToolsets:
		var spec struct {
			Tools []string `json:"tools,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		cols["tools"] = strings.Join(spec.Tools, ", ")
	case kindMCPConfigs:
		var spec struct {
			Servers map[string]json.RawMessage `json:"servers,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		keys := make([]string, 0, len(spec.Servers))
		for k := range spec.Servers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		cols["servers"] = strings.Join(keys, ", ")
	case kindSignals:
		spec := decodeSpec[signalSpec](o.Spec)
		status := decodeSpec[signalStatus](o.Status)
		cols["source"] = spec.SourceRef.Name
		cols["initiationId"] = spec.InitiationID
		cols["phase"] = status.Phase
		if status.Reason != "" {
			cols["reason"] = status.Reason
		}
	case kindConversations:
		v := conversationView(o)
		cols["phase"] = v.Status.Phase
		cols["profile"] = v.Spec.ProfileRef.Name
		if v.Spec.CoordinatorRef != nil {
			cols["coordinator"] = v.Spec.CoordinatorRef.Name
		}
		if v.Spec.CausedBy != nil {
			cols["causedBy"] = v.Spec.CausedBy.Parent
		}
	case kindAgentCapabilities:
		spec := decodeSpec[agentCapabilitySpec](o.Spec)
		cols["profile"] = spec.ProfileRef.Name
		if spec.RuntimeRef != nil {
			cols["runtime"] = spec.RuntimeRef.Name
		}
		if spec.Toolsets != nil {
			cols["toolsets"] = joinRefs(spec.Toolsets.Refs)
		}
		if spec.MCPConfigs != nil {
			cols["mcpConfigs"] = joinRefs(spec.MCPConfigs.Refs)
		}
	case kindCoordinators:
		spec := decodeSpec[coordinatorSpec](o.Spec)
		cols["sources"] = joinRefs(spec.SignalSourceRefs)
		cols["escalatesTo"] = joinRefs(spec.ChannelRefs)
		if spec.AgentRef != nil {
			cols["capability"] = spec.AgentRef.Name
		} else {
			cols["profile"] = spec.ProfileRef.Name
		}
		names := make([]string, 0, len(spec.Agents))
		for _, a := range spec.Agents {
			names = append(names, a.Name)
		}
		cols["agents"] = strings.Join(names, ", ")
	}
	for k, v := range cols {
		if v == "" {
			delete(cols, k)
		}
	}
	return cols
}

func joinRefs(refs []Ref) string {
	names := make([]string, 0, len(refs))
	for _, r := range refs {
		names = append(names, r.Name)
	}
	return strings.Join(names, ", ")
}

// Detail is one CR with everything the detail view needs.
type Detail struct {
	Object     *Object      `json:"object"`
	Health     Health       `json:"health"`
	Conditions []Condition  `json:"conditions,omitempty"`
	YAML       string       `json:"yaml"`
	UsedBy     []InboundRef `json:"usedBy"`
	Findings   []Finding    `json:"findings"`
	// Resolved is present on Pipeline detail ONLY, fetched from the manager and
	// rendered verbatim. The console must not recompute capability composition —
	// see manager.go.
	Resolved      *ResolvedCapabilities `json:"resolved,omitempty"`
	ResolvedError string                `json:"resolvedError,omitempty"`
}

// DetailFor projects one object into the detail a kind page shows, WITHOUT the
// manager's resolved capabilities.
//
// Resolved composition is the manager's answer and is fetched per request — the
// console must not recompute it — so the stream cannot carry it, and a Pipeline
// detail is therefore re-read rather than applied. Every other kind's detail is
// this projection whole.
func (a *API) DetailFor(kind string, obj *Object) Detail {
	h, _, _ := health(obj)
	out := Detail{
		Object: obj, Health: h, Conditions: obj.Conditions(),
		YAML: objectYAML(obj), UsedBy: a.inboundRefs(kind, obj.Metadata.Name), Findings: []Finding{},
	}
	for _, f := range a.findings() {
		if f.Kind == kind && f.Name == obj.Metadata.Name {
			out.Findings = append(out.Findings, f)
		}
	}
	return out
}

func (a *API) handleDetail(w http.ResponseWriter, r *http.Request) {
	kind, name := r.PathValue(pathKind), r.PathValue(pathName)
	if !knownKind(kind) {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: "unknown kind " + kind})
		return
	}
	obj := a.cache.Get(kind, name)
	if obj == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{fieldError: Singular[kind] + " " + name + " not found"})
		return
	}
	out := a.DetailFor(kind, obj)
	if kind == kindPipelines {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if res, err := a.mgr.Resolved(ctx, name); err == nil {
			out.Resolved = res
		} else {
			out.ResolvedError = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// objectYAML renders the object as YAML, matching what `kubectl get -o yaml`
// shows for the fields the console holds. Reconstructed rather than passed
// through: the cache stores parsed metadata plus untouched spec/status, and
// re-serializing keeps a stable field order.
func objectYAML(o *Object) string {
	apiVersion := APIGroup + "/" + APIVersion
	if gv, ok := groupVersion[o.Kind]; ok {
		apiVersion = strings.TrimPrefix(gv.Group+"/", "/") + gv.Version
	}
	doc := map[string]any{
		"apiVersion": apiVersion,
		"kind":       Singular[o.Kind],
	}
	// round-trip metadata through JSON so the encoder sees plain values
	if b, err := json.Marshal(o.Metadata); err == nil {
		var v any
		if json.Unmarshal(b, &v) == nil {
			doc["metadata"] = v
		}
	}
	for key, raw := range map[string]json.RawMessage{"spec": o.Spec, "status": o.Status} {
		if len(raw) == 0 {
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) == nil {
			doc[key] = v
		}
	}
	return encodeYAML(doc)
}

// summaryLine is the one key fact per kind worth showing in a list.
func summaryLine(o *Object) string {
	switch o.Kind {
	case kindPipelines:
		return pipelineSummary(decodeSpec[pipelineSpec](o.Spec))
	case kindChannels, kindSignalSources:
		if adapter := decodeSpec[servedSpec](o.Spec).Adapter; adapter != "" {
			return "adapter " + adapter
		}
	case kindSignals:
		status := decodeSpec[signalStatus](o.Status)
		if status.Reason != "" {
			return strings.ToLower(status.Phase) + " (" + status.Reason + ")"
		}
		if status.Phase != "" {
			return strings.ToLower(status.Phase)
		}
	case kindAgentProfiles:
		spec := decodeSpec[profileSpec](o.Spec)
		if spec.RuntimeRef.Name != "" {
			return "runtime " + spec.RuntimeRef.Name
		}
	case kindConversations:
		v := conversationView(o)
		if v.Spec.CausedBy != nil {
			return "member of " + v.Spec.CausedBy.Parent
		}
		if v.Status.Phase != "" {
			return strings.ToLower(v.Status.Phase)
		}
	case kindAgentCapabilities:
		spec := decodeSpec[agentCapabilitySpec](o.Spec)
		if spec.ProfileRef.Name != "" {
			return "profile " + spec.ProfileRef.Name
		}
	case kindCoordinators:
		spec := decodeSpec[coordinatorSpec](o.Spec)
		return plural(len(spec.Agents), "agent")
	}
	return ""
}

func pipelineSummary(spec pipelineSpec) string {
	parts := []string{"profile " + spec.ProfileRef.Name}
	if spec.CapabilityRef != nil {
		parts = []string{"capability " + spec.CapabilityRef.Name}
	}
	if n := len(spec.SignalSourceRefs); n > 0 {
		parts = append(parts, plural(n, "source"))
	}
	if n := len(spec.ChannelRefs); n > 0 {
		parts = append(parts, plural(n, "channel"))
	}
	return strings.Join(parts, ", ")
}

// knownKind reports whether the generic configuration surface (this file,
// and the delta projection in api.go) recognizes kind. ConfigurableKinds,
// not the bare Kinds the Kubernetes watch is scoped to, since conversations
// and signals are known here too — just sourced from the manager's state
// read surface instead (state.go).
func knownKind(kind string) bool {
	for _, k := range ConfigurableKinds {
		if k == kind {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set(headerContentType, mimeJSON)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
