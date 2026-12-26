package kernel

// What a conversation's runtime pod and its volumes are called. The runtimes
// module builds the pod, but the names are read by the conversation reconciler,
// the status read, the orphan sweep, the Pipeline's claim renderer and the
// adapter workload builder — five places, three modules and the foundation, so
// a name spelled once here cannot drift between them (manager-modulith D3).

const (
	// LabelApp marks runtime pods; LabelAppValue is its value.
	LabelApp      = "app.kubernetes.io/name"
	LabelAppValue = "agentops-runtime"
	// LabelConversation binds a pod to its conversation's Name.
	LabelConversation = "agentops.dev/conversation"
	// LabelConversationID carries the conversation's ID, not its Name — a pod
	// of a reused name must still resolve to the conversation that created it
	// (design Decision 7, conversation-identity).
	LabelConversationID = "agentops.dev/conversation-id"
)

// PodName is a conversation's runtime pod.
func PodName(convName string) string { return "agentops-conv-" + convName }

// Volume names one of the two things a conversation persists. The string is
// the claim-name suffix as well as the label, so the two cannot drift.
type Volume string

const (
	// VolumeContext: a conversation's accumulated context.
	VolumeContext Volume = "context"
	// VolumeWorkspace: the repository checkout, one subdirectory per
	// conversation.
	VolumeWorkspace Volume = "workspace"
)

// PipelineClaimName is the claim the MANAGER renders for a Pipeline binding
// that names a PersistentVolume.
//
// Derived rather than declared, and per (pipeline, volume), so that two routes
// naming two volumes never collide and re-reconciling one is idempotent. It is
// not a Pipeline field because an operator choosing the claim name would be
// choosing an object the manager then has to adopt or refuse.
func PipelineClaimName(pipeline string, vol Volume) string {
	return "agentops-" + pipeline + "-" + string(vol)
}
