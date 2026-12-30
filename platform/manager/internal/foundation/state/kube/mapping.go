package kube

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// This file is the one place state.ConversationRecord (and state.Run,
// state.Blob) is mapped to and from the v1alpha1 CRD types it mirrors
// (design D-1: "the kube backend maps records to the existing CRDs"). Every
// function pair is named toRecord/applySpecAndMeta+applyStatus for the
// control record, and toX/toAPIX for every nested shape, so a field added to
// record.go without its pair here is easy to spot by the asymmetry.

// toRecord maps a Conversation to the record it carries (api -> state),
// used by Get/List/Watch.
func toRecord(conv *agentopsv1alpha1.Conversation) state.ConversationRecord {
	s := conv.Spec
	st := conv.Status

	rec := state.ConversationRecord{
		Name: conv.Name,

		ID:                  string(conv.UID),
		CreatedAt:           conv.CreationTimestamp.Time.UTC(),
		DeletionRequestedAt: metaTimeToTimePtr(conv.DeletionTimestamp),
		Finalizers:          conv.Finalizers,
		NameBase:            conv.Labels[agentopsv1alpha1.LabelNameBase],

		CoordinatorRef:        objectRefToRef(s.CoordinatorRef),
		EscalationChannelRefs: objectRefsToRefs(s.EscalationChannelRefs),
		TurnLimit:             s.TurnLimit,
		ChannelRefs:           objectRefsToRefs(s.ChannelRefs),
		ProfileRef:            s.ProfileRef.Name,
		PipelineRef:           objectRefToRef(s.PipelineRef),
		Title:                 s.Title,
		CorrelationID:         s.CorrelationID,
		RuntimeRef:            objectRefToRef(s.RuntimeRef),
		ServiceAccountName:    s.ServiceAccountName,
		ContextClaimName:      s.ContextClaimName,
		WorkspaceClaimName:    s.WorkspaceClaimName,
		WorkspaceOwnerID:      s.WorkspaceOwnerID,
		WorkspaceRepos:        s.WorkspaceRepos,
		WorkspaceSubPath:      s.WorkspaceSubPath,
		RepoContext:           s.RepoContext,
		Repositories:          toStateRepositories(s.Repositories),
		AgentFile:             toStateAgentFile(s.AgentFile),
		WorkingDir:            s.WorkingDir,
		// Deprecated field, still mapped for one release so the migration can read it (state/legacy.go).
		Inputs: toStateInputItems(s.Inputs), //nolint:staticcheck // deprecated, still mapped for the one release the migration reads it

		Phase:            string(st.Phase),
		Threads:          toStateThreadBindings(st.Threads),
		RuntimeContextID: st.RuntimeContextID,
		SessionID:        st.SessionID,
		RuntimePod:       st.RuntimePod,
		// Deprecated fields, still mapped for one release so the migration can read them (state/legacy.go).
		ProcessedInputIDs:       st.ProcessedInputIDs,
		LastActivity:            metaTimeToTimePtr(st.LastActivity),
		ClosedAt:                metaTimeToTimePtr(st.ClosedAt),
		EscalatedAt:             metaTimeToTimePtr(st.EscalatedAt),
		EscalationMessage:       st.EscalationMessage,
		CloseReason:             st.CloseReason,
		Brief:                   st.Brief,
		ThreadsArchived:         st.ThreadsArchived,
		Reopens:                 st.Reopens,
		RuntimeStartFailures:    st.RuntimeStartFailures,
		LastRuntimeStartFailure: metaTimeToTimePtr(st.LastRuntimeStartFailure),
		Conditions:              toStateConditions(st.Conditions),
	}

	mapSpecBindings(&rec, s)
	mapRunState(&rec, st)
	return rec
}

// mapSpecBindings maps the optional, pointer-shaped parts of the spec: where a
// conversation came from and what it is bound to.
func mapSpecBindings(rec *state.ConversationRecord, s agentopsv1alpha1.ConversationSpec) {
	if s.CausedBy != nil {
		rec.CausedBy = &state.Provenance{Parent: s.CausedBy.Parent, Entry: s.CausedBy.Entry}
	}
	if s.Signal != nil {
		rec.Signal = &state.SignalProvenance{
			SourceRef: objectRefToRef(s.Signal.SourceRef),
			Labels:    s.Signal.Labels,
			Severity:  string(s.Signal.Severity),
		}
	}
	if s.OriginReader != nil {
		rec.OriginReader = &state.OriginReader{Channel: s.OriginReader.Channel, Key: s.OriginReader.Key}
	}
	if s.Toolsets != nil {
		rec.Toolsets = &state.ToolsetBinding{Mode: s.Toolsets.Mode, Refs: objectRefsToRefs(s.Toolsets.Refs)}
	}
	if s.MCPConfigs != nil {
		rec.MCPConfigs = &state.ToolingBinding{Refs: objectRefsToRefs(s.MCPConfigs.Refs)}
	}
}

// mapRunState maps the optional, pointer-shaped parts of the status: the
// inflight run, the budget and the context checkpoint.
func mapRunState(rec *state.ConversationRecord, st agentopsv1alpha1.ConversationStatus) {
	if st.Inflight != nil {
		rec.Inflight = &state.InflightRun{
			RunID: st.Inflight.RunID,
			// Deprecated, see state/legacy.go.
			InputIDs:     st.Inflight.InputIDs,
			TaskUID:      st.Inflight.TaskUID,
			ClaimToken:   st.Inflight.ClaimToken,
			DispatchedAt: st.Inflight.DispatchedAt.Time.UTC(),
			Moved:        st.Inflight.Moved,
		}
	}
	if st.Budget != nil {
		rec.Budget = &state.ConversationBudget{
			MaxAgents:     st.Budget.MaxAgents,
			MaxTurns:      st.Budget.MaxTurns,
			Deadline:      metaTimeToTimePtr(st.Budget.Deadline),
			AgentsInvoked: st.Budget.AgentsInvoked,
			Turns:         st.Budget.Turns,

			MaxMemberTurns:     st.Budget.MaxMemberTurns,
			MaxParallelMembers: st.Budget.MaxParallelMembers,
			DeadlineWindow:     time.Duration(st.Budget.DeadlineWindowSeconds) * time.Second,
			WindowStart:        metaTimeToTimePtr(st.Budget.WindowStart),
		}
	}
	if st.ContextCheckpoint != nil {
		rec.ContextCheckpoint = &state.ContextCheckpoint{
			At:         st.ContextCheckpoint.At.Time.UTC(),
			Generation: st.ContextCheckpoint.Generation,
			Quiesced:   st.ContextCheckpoint.Quiesced,
			Bytes:      st.ContextCheckpoint.Bytes,
		}
	}
}

// applySpecAndMeta writes rec's spec-shaped fields onto conv (state -> api).
// Paired with applyStatus below — see store.go's Update for why the two are
// separate apiserver calls.
func applySpecAndMeta(conv *agentopsv1alpha1.Conversation, rec state.ConversationRecord) {
	s := &conv.Spec

	// Finalizers and the two lookup labels are the only metadata the record
	// models. Every other label, annotation and owner reference on conv is
	// left as the apiserver holds it. The labels mirror CausedBy.Parent and
	// NameBase exactly as the callers that wrote them by hand did (api
	// LabelCausedBy, LabelNameBase), so an object is unchanged on the wire.
	conv.Finalizers = rec.Finalizers
	setLabel(conv, agentopsv1alpha1.LabelNameBase, rec.NameBase)
	parent := ""
	if rec.CausedBy != nil {
		parent = rec.CausedBy.Parent
	}
	setLabel(conv, agentopsv1alpha1.LabelCausedBy, parent)

	s.CausedBy = nil
	if rec.CausedBy != nil {
		s.CausedBy = &agentopsv1alpha1.Provenance{Parent: rec.CausedBy.Parent, Entry: rec.CausedBy.Entry}
	}
	s.CoordinatorRef = refToObjectRef(rec.CoordinatorRef)
	s.EscalationChannelRefs = refsToObjectRefs(rec.EscalationChannelRefs)
	s.TurnLimit = rec.TurnLimit
	s.ChannelRefs = refsToObjectRefs(rec.ChannelRefs)
	s.ProfileRef = agentopsv1alpha1.ObjectRef{Name: rec.ProfileRef}
	s.PipelineRef = refToObjectRef(rec.PipelineRef)

	s.Signal = nil
	if rec.Signal != nil {
		s.Signal = &agentopsv1alpha1.SignalProvenance{
			SourceRef: refToObjectRef(rec.Signal.SourceRef),
			Labels:    rec.Signal.Labels,
			Severity:  agentopsv1alpha1.Severity(rec.Signal.Severity),
		}
	}
	s.Title = rec.Title
	s.CorrelationID = rec.CorrelationID

	s.OriginReader = nil
	if rec.OriginReader != nil {
		s.OriginReader = &agentopsv1alpha1.OriginReader{Channel: rec.OriginReader.Channel, Key: rec.OriginReader.Key}
	}

	s.Toolsets = nil
	if rec.Toolsets != nil {
		s.Toolsets = &agentopsv1alpha1.ToolsetBinding{Mode: rec.Toolsets.Mode, Refs: refsToObjectRefs(rec.Toolsets.Refs)}
	}
	s.MCPConfigs = nil
	if rec.MCPConfigs != nil {
		s.MCPConfigs = &agentopsv1alpha1.ToolingBinding{Refs: refsToObjectRefs(rec.MCPConfigs.Refs)}
	}

	s.RuntimeRef = refToObjectRef(rec.RuntimeRef)
	s.ServiceAccountName = rec.ServiceAccountName
	s.ContextClaimName = rec.ContextClaimName
	s.WorkspaceClaimName = rec.WorkspaceClaimName
	s.WorkspaceOwnerID = rec.WorkspaceOwnerID
	s.WorkspaceRepos = rec.WorkspaceRepos
	s.WorkspaceSubPath = rec.WorkspaceSubPath
	s.RepoContext = rec.RepoContext
	s.Repositories = toAPIRepositories(rec.Repositories)
	s.AgentFile = toAPIAgentFile(rec.AgentFile)
	s.WorkingDir = rec.WorkingDir
	// Deprecated, still mapped for one release (state/legacy.go).
	s.Inputs = toAPIInputItems(rec.Inputs)
}

// setLabel sets label k to v on conv, or removes it when v is empty — the
// record, not the object, is the source of truth for the labels it models.
func setLabel(conv *agentopsv1alpha1.Conversation, k, v string) {
	if v == "" {
		delete(conv.Labels, k)
		return
	}
	if conv.Labels == nil {
		conv.Labels = map[string]string{}
	}
	conv.Labels[k] = v
}

// applyStatus writes rec's status-shaped fields onto conv (state -> api).
// Deliberately never touches conv.Status.Runs: runs are the append-only
// sub-record the Runs capability owns, never part of a Create/Update record.
func applyStatus(conv *agentopsv1alpha1.Conversation, rec state.ConversationRecord) {
	st := &conv.Status

	st.Phase = agentopsv1alpha1.ConversationPhase(rec.Phase)
	st.Threads = toAPIThreadBindings(rec.Threads)
	st.RuntimeContextID = rec.RuntimeContextID
	st.SessionID = rec.SessionID
	st.RuntimePod = rec.RuntimePod

	st.Inflight = nil
	if rec.Inflight != nil {
		st.Inflight = &agentopsv1alpha1.InflightRun{
			RunID: rec.Inflight.RunID,
			// Deprecated, see state/legacy.go.
			InputIDs:     rec.Inflight.InputIDs,
			TaskUID:      rec.Inflight.TaskUID,
			ClaimToken:   rec.Inflight.ClaimToken,
			DispatchedAt: metav1.NewTime(rec.Inflight.DispatchedAt),
			Moved:        rec.Inflight.Moved,
		}
	}

	// Deprecated, still mapped for one release (state/legacy.go).
	st.ProcessedInputIDs = rec.ProcessedInputIDs
	st.LastActivity = timeToMetaTimePtr(rec.LastActivity)
	st.ClosedAt = timeToMetaTimePtr(rec.ClosedAt)

	st.Budget = nil
	if rec.Budget != nil {
		st.Budget = &agentopsv1alpha1.ConversationBudget{
			MaxAgents:     rec.Budget.MaxAgents,
			MaxTurns:      rec.Budget.MaxTurns,
			Deadline:      timeToMetaTimePtr(rec.Budget.Deadline),
			AgentsInvoked: rec.Budget.AgentsInvoked,
			Turns:         rec.Budget.Turns,

			MaxMemberTurns:        rec.Budget.MaxMemberTurns,
			MaxParallelMembers:    rec.Budget.MaxParallelMembers,
			DeadlineWindowSeconds: int64(rec.Budget.DeadlineWindow / time.Second),
			WindowStart:           timeToMetaTimePtr(rec.Budget.WindowStart),
		}
	}

	st.EscalatedAt = timeToMetaTimePtr(rec.EscalatedAt)
	st.EscalationMessage = rec.EscalationMessage
	st.CloseReason = rec.CloseReason
	st.Brief = rec.Brief
	st.ThreadsArchived = rec.ThreadsArchived
	st.Reopens = rec.Reopens

	st.ContextCheckpoint = nil
	if rec.ContextCheckpoint != nil {
		st.ContextCheckpoint = &agentopsv1alpha1.ContextCheckpoint{
			At:         metav1.NewTime(rec.ContextCheckpoint.At),
			Generation: rec.ContextCheckpoint.Generation,
			Quiesced:   rec.ContextCheckpoint.Quiesced,
			Bytes:      rec.ContextCheckpoint.Bytes,
		}
	}

	st.RuntimeStartFailures = rec.RuntimeStartFailures
	st.LastRuntimeStartFailure = timeToMetaTimePtr(rec.LastRuntimeStartFailure)
	st.Conditions = toAPIConditions(rec.Conditions)
}

// toRun maps one recorded run (api -> state).
func toRun(rs agentopsv1alpha1.RunStatus) state.Run {
	return state.Run{
		RunID:           rs.RunID,
		JobKind:         rs.JobKind,
		Status:          rs.Status,
		ExitCode:        rs.ExitCode,
		Result:          rs.Result,
		StartedAt:       metaTimeToTimePtr(rs.StartedAt),
		FinishedAt:      metaTimeToTimePtr(rs.FinishedAt),
		InputIDs:        rs.InputIDs,
		DeliveryTracked: rs.DeliveryTracked,
		Delivered:       rs.Delivered,
		RoutedToParent:  rs.RoutedToParent,
		Inputs:          toStateRecordedInputs(rs.Inputs),
	}
}

// toRunStatus maps one run (state -> api).
func toRunStatus(r state.Run) agentopsv1alpha1.RunStatus {
	return agentopsv1alpha1.RunStatus{
		RunID:           r.RunID,
		JobKind:         r.JobKind,
		Status:          r.Status,
		ExitCode:        r.ExitCode,
		Result:          r.Result,
		StartedAt:       timeToMetaTimePtr(r.StartedAt),
		FinishedAt:      timeToMetaTimePtr(r.FinishedAt),
		InputIDs:        r.InputIDs,
		DeliveryTracked: r.DeliveryTracked,
		Delivered:       r.Delivered,
		RoutedToParent:  r.RoutedToParent,
		Inputs:          toAPIRecordedInputs(r.Inputs),
	}
}

// toStateRepositories/toAPIRepositories map a conversation's snapshotted
// repository list (api -> state, state -> api). KeepGit's pointer-vs-bool
// asymmetry is deliberate (state.RepositoryEntry's own doc): the CRD side
// carries the CRD's optional-with-default shape, the record side carries
// the already-resolved value.
func toStateRepositories(rs []agentopsv1alpha1.RepositoryEntry) []state.RepositoryEntry {
	if rs == nil {
		return nil
	}
	out := make([]state.RepositoryEntry, len(rs))
	for i, r := range rs {
		out[i] = state.RepositoryEntry{
			Name: r.Name, URL: r.URL, Ref: r.Ref,
			Auth: toStateRepoAuth(r.Auth), KeepGit: r.KeepsGit(),
		}
	}
	return out
}

func toAPIRepositories(rs []state.RepositoryEntry) []agentopsv1alpha1.RepositoryEntry {
	if rs == nil {
		return nil
	}
	out := make([]agentopsv1alpha1.RepositoryEntry, len(rs))
	for i, r := range rs {
		keepGit := r.KeepGit
		out[i] = agentopsv1alpha1.RepositoryEntry{
			Name: r.Name, URL: r.URL, Ref: r.Ref,
			Auth: toAPIRepoAuth(r.Auth), KeepGit: &keepGit,
		}
	}
	return out
}

func toStateRepoAuth(a *agentopsv1alpha1.RepoAuth) *state.RepoAuth {
	if a == nil {
		return nil
	}
	return &state.RepoAuth{Type: string(a.Type), SecretRef: a.SecretRef.Name}
}

func toAPIRepoAuth(a *state.RepoAuth) *agentopsv1alpha1.RepoAuth {
	if a == nil {
		return nil
	}
	return &agentopsv1alpha1.RepoAuth{
		Type:      agentopsv1alpha1.RepoAuthType(a.Type),
		SecretRef: agentopsv1alpha1.ObjectRef{Name: a.SecretRef},
	}
}

func toStateAgentFile(f *agentopsv1alpha1.AgentFileRef) *state.AgentFileRef {
	if f == nil {
		return nil
	}
	return &state.AgentFileRef{Repo: f.Repo, Path: f.Path}
}

func toAPIAgentFile(f *state.AgentFileRef) *agentopsv1alpha1.AgentFileRef {
	if f == nil {
		return nil
	}
	return &agentopsv1alpha1.AgentFileRef{Repo: f.Repo, Path: f.Path}
}

func toStateInputItems(items []agentopsv1alpha1.InputItem) []state.InputItem {
	if items == nil {
		return nil
	}
	out := make([]state.InputItem, len(items))
	for i, it := range items {
		out[i] = state.InputItem{
			ID:         it.ID,
			Type:       string(it.Type),
			Agent:      it.Agent,
			Payload:    it.Payload,
			PayloadRef: objectRefToKey(it.PayloadRef),
			Origin:     toStateInputOrigin(it.Origin),
			ReceivedAt: it.ReceivedAt.Time.UTC(),
		}
	}
	return out
}

// toAPIInputItems maps the record's queue back to v1alpha1.InputItem.
// Agent (api/v1alpha1.InputItem.Agent, deprecated) has no counterpart in
// state.InputItem and is never set here: nothing in this contract writes
// it (record.go's own comment on the field), and nothing yet calls into
// this backend to round-trip an existing value (section 4 of the
// state-store change is out of scope for this package).
func toAPIInputItems(items []state.InputItem) []agentopsv1alpha1.InputItem {
	if items == nil {
		return nil
	}
	out := make([]agentopsv1alpha1.InputItem, len(items))
	for i, it := range items {
		out[i] = agentopsv1alpha1.InputItem{
			ID:         it.ID,
			Type:       agentopsv1alpha1.InputType(it.Type),
			Agent:      it.Agent,
			Payload:    it.Payload,
			PayloadRef: keyToObjectRef(it.PayloadRef),
			Origin:     toAPIInputOrigin(it.Origin),
			ReceivedAt: metav1.NewTime(it.ReceivedAt),
		}
	}
	return out
}

func toStateInputOrigin(o *agentopsv1alpha1.InputOrigin) *state.InputOrigin {
	if o == nil {
		return nil
	}
	return &state.InputOrigin{Kind: string(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
}

func toAPIInputOrigin(o *state.InputOrigin) *agentopsv1alpha1.InputOrigin {
	if o == nil {
		return nil
	}
	return &agentopsv1alpha1.InputOrigin{Kind: agentopsv1alpha1.OriginKind(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
}

func toStateRecordedInputs(ris []agentopsv1alpha1.RecordedInput) []state.RecordedInput {
	if ris == nil {
		return nil
	}
	out := make([]state.RecordedInput, len(ris))
	for i, ri := range ris {
		out[i] = toStateRecordedInput(ri)
	}
	return out
}

func toAPIRecordedInputs(ris []state.RecordedInput) []agentopsv1alpha1.RecordedInput {
	if ris == nil {
		return nil
	}
	out := make([]agentopsv1alpha1.RecordedInput, len(ris))
	for i, ri := range ris {
		out[i] = toAPIRecordedInput(ri)
	}
	return out
}

func toStateRecordedInput(r agentopsv1alpha1.RecordedInput) state.RecordedInput {
	return state.RecordedInput{
		ID:         r.ID,
		Type:       string(r.Type),
		Text:       r.Text,
		Truncated:  r.Truncated,
		PayloadRef: objectRefToKey(r.PayloadRef),
		Surface:    r.Surface,
		Sender:     r.Sender,
		Origin:     string(r.Origin),
		ReceivedAt: metaTimeToTimePtr(r.ReceivedAt),
	}
}

func toAPIRecordedInput(r state.RecordedInput) agentopsv1alpha1.RecordedInput {
	return agentopsv1alpha1.RecordedInput{
		ID:         r.ID,
		Type:       agentopsv1alpha1.InputType(r.Type),
		Text:       r.Text,
		Truncated:  r.Truncated,
		PayloadRef: keyToObjectRef(r.PayloadRef),
		Surface:    r.Surface,
		Sender:     r.Sender,
		Origin:     agentopsv1alpha1.OriginKind(r.Origin),
		ReceivedAt: timeToMetaTimePtr(r.ReceivedAt),
	}
}
