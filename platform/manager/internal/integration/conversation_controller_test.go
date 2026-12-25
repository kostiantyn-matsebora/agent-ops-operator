package integration

import (
	ctrl "sigs.k8s.io/controller-runtime"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	conversationstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/trigger"
)

// setupConversationController attaches the conversation reconciler to mgr the
// way the conversations module does: the handler's command on a processor, the
// controller trigger sending it.
func setupConversationController(mgr ctrl.Manager, r *handler.ConversationReconciler) error {
	if r.Commands == nil {
		r.Commands = command.NewProcessor(nil)
	}
	r.RegisterCommands()
	return (&conversationstrigger.Conversation{
		Commands: r.Commands, Conversations: r.Conversations, Namespace: r.Namespaces.Conversations,
		Concurrency: r.ConcurrencyOrDefault(), MapPendingOnPodDelete: r.MapRuntimePodToPending,
	}).SetupWithManager(mgr)
}
