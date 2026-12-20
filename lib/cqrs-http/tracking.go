package httptransport

import (
	"net/http"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// TaskStatus is the body the tracking endpoint returns: an execution's state
// and, after a failure, its code and detail.
type TaskStatus struct {
	ID     string             `json:"id"`
	State  command.TaskState  `json:"state"`
	Queue  command.Queue      `json:"queue"`
	Kind   command.Kind       `json:"kind"`
	Code   command.ErrorCode  `json:"code,omitempty"`
	Detail string             `json:"detail,omitempty"`
}

// Tracking serves an execution's status by its id — a read over the task log.
// Mount it at "GET /state/tasks/{id}". A consumed task is absent (404): its id
// stays suppressed for the dedup window only, the append-only contract.
func Tracking(t command.Transport) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" {
			writeDecodeError(w, errMissingID)
			return
		}
		task, err := t.GetTask(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, TaskStatus{
			ID: task.UID, State: task.State, Queue: task.Queue, Kind: task.Kind,
			Code: task.Code, Detail: task.Detail,
		})
	}
}