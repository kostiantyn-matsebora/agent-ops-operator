package kernel

// LabelPipeline is honored when present, but nothing in this system writes it.
const LabelPipeline = "agentops.dev/pipeline"

// AttributePipeline maps a Conversation back to the Pipeline that originated
// it, and returns "" when that cannot be established.
//
// A Conversation now RECORDS its origin in spec.pipelineRef, so the usual
// answer is a read, not a guess. That matters most where inference was weakest:
// a shared signal source fans out to several pipelines, and two of them with
// the same profile and channels used to be indistinguishable here — both
// conversations showed as unattributed.
//
// The fallback below is for conversations that predate the field, and it is
// inference: the profile must match and the pipeline's channels must all be
// bound (the router appends the originating channel, so the conversation's set
// can be a superset). An exact channel-set match wins over a subset match;
// genuine ambiguity returns "" rather than guessing, and the UI shows the
// conversation as unattributed. Re-wiring a pipeline detaches its older
// conversations from the fallback — honest, since they were started by wiring
// that no longer exists — while a recorded ref keeps naming the pipeline it
// really came from.
func AttributePipeline(conv *Object, pipelines []*Object) string { //nolint:cyclop,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	view := ConversationView(conv)
	if view.Spec.PipelineRef != nil && view.Spec.PipelineRef.Name != "" {
		for _, p := range pipelines {
			if p.Metadata.Name == view.Spec.PipelineRef.Name {
				return p.Metadata.Name
			}
		}
		// The pipeline is gone (or not visible). The conversation still came
		// from it, but naming something the reader cannot open is worse than
		// showing it unattributed — and the binding-based fallback would be
		// answering a question the ref already answered.
		return ""
	}
	if name := conv.Metadata.Labels[LabelPipeline]; name != "" {
		for _, p := range pipelines {
			if p.Metadata.Name == name {
				return name
			}
		}
	}
	convChannels := map[string]bool{}
	for _, ref := range view.Spec.ChannelRefs {
		convChannels[ref.Name] = true
	}
	var exact, subset []string
	for _, p := range pipelines {
		spec := Decode[PipelineSpec](p.Spec)
		if spec.ProfileRef.Name != view.Spec.ProfileRef.Name {
			continue
		}
		covered := true
		for _, ref := range spec.ChannelRefs {
			if !convChannels[ref.Name] {
				covered = false
				break
			}
		}
		if !covered {
			continue
		}
		if len(spec.ChannelRefs) == len(convChannels) {
			exact = append(exact, p.Metadata.Name)
		} else {
			subset = append(subset, p.Metadata.Name)
		}
	}
	if len(exact) == 1 {
		return exact[0]
	}
	if len(exact) == 0 && len(subset) == 1 {
		return subset[0]
	}
	return ""
}

// AttributeCoordinator maps a Conversation back to the Coordinator it is the
// ROOT of, or "" when it is not one.
//
// No fallback: every Coordinator-rooted conversation records
// spec.coordinatorRef at creation (there is no predating generation to infer
// for, unlike AttributePipeline), so this is a direct read.
//
// It does NOT check the live Coordinator list. coordinatorRef is provenance,
// snapshotted once, and SHALL survive the Coordinator being edited or
// deleted — the same guarantee escalate() and the budget snapshot already
// have. Requiring the Coordinator to still exist silently wiped attribution
// for a perfectly ordinary case: a Coordinator removed or renamed after it
// opened conversations that are still running or still worth reading.
func AttributeCoordinator(conv *Object, coordinators []*Object) string {
	ref := ConversationView(conv).Spec.CoordinatorRef
	if ref == nil || ref.Name == "" {
		return ""
	}
	return ref.Name
}
