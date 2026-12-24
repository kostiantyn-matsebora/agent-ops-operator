package stateclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/baseclient"
)

// State is a client for the manager's state read surface
// (state-store-generic-contract, design D-5/D-6) — plain net/http against the
// manager's in-cluster Service, not the Kubernetes API server. Unlike the
// Kube client this replaces, it needs no CA trust pool of its own: the
// manager's Service terminates no TLS inside the cluster, so an ordinary
// http.Client is the whole transport.
type State struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// NewState builds a client from the manager's Service URL and the
// STATE_READ_TOKEN the chart's stateReadAuth Secret projects into this
// CronJob's env (design D-6). Housekeeping holds no derived adapter token and
// must not hold the master token — this credential opens /state/* alone.
func NewState(baseURL, token string) *State {
	return &State{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

// Conversation is the slice of a Conversation this job reads. Deliberately
// tiny: a name (display only now — see ReclaimWorkspaces), the ID a
// workspace directory is actually named for, the context handle that keeps
// a transcript referenced, and the owner this conversation's own workspace
// mounts when it shares one (member-shared-workspace, design D8).
//
// NOTE the absence of a phase field, and keep it absent. See ListConversations.
type Conversation struct {
	Name      string
	ID        string
	ContextID string
	// OwnerID is the resolved `spec.workspaceOwnerID` this conversation's
	// workspace mounts — the conversation ID whose directory this one
	// shares, never its own. Empty when this conversation owns its own
	// workspace, i.e. isn't sharing.
	OwnerID string
}

// stateConversationsEnvelope is the wire shape of GET /state/conversations:
// {"revision", "items": [record]} — see design D-5. Only the fields this job
// reads are decoded; the rest of each record (status run history) is
// ignored. `id` is the manager's own backend-minted system identity
// (conversation-identity Decision 1/7) — a runtime pod's workspace subPath
// is named for it, not for `name`, since a name can be reused across two
// different lives of a conversation and the ID never is.
type stateConversationsEnvelope struct {
	Items []struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		Spec struct {
			WorkspaceOwnerID string `json:"workspaceOwnerID"`
		} `json:"spec"`
		Status struct {
			RuntimeContextID string `json:"runtimeContextId"`
			SessionID        string `json:"sessionId"`
		} `json:"status"`
	} `json:"items"`
}

// ListConversations returns EVERY conversation the manager's state read
// surface serves.
//
// PHASE-BLIND, and that is the property the whole design rests on. A closed
// conversation still has a CR, so its workspace and its transcripts are
// protected by the same rule that identifies an orphan — this job needs no
// knowledge of phases, no closed list and no second rule. GET
// /state/conversations is itself phase-blind by design (no filter), so this
// client adds none.
//
// A future "optimisation" that filtered to live conversations here, to avoid
// looking at ones nobody is using, would reclaim the workspace of every
// conversation an operator was deliberately keeping. Do not add a phase filter.
func (s *State) ListConversations(ctx context.Context) ([]Conversation, error) {
	resp, err := s.get(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing conversations: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("listing conversations: %s: %s", resp.Status, baseclient.ReadErrorBody(resp.Body))
	}
	var env stateConversationsEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decoding conversation listing: %w", err)
	}
	out := make([]Conversation, 0, len(env.Items))
	for _, it := range env.Items {
		// Dual-read: sessionId is the retired spelling of runtimeContextId, and
		// a conversation written by an older manager still carries only that.
		// Missing it here would make its transcript look unreferenced.
		id := it.Status.RuntimeContextID
		if id == "" {
			id = it.Status.SessionID
		}
		out = append(out, Conversation{Name: it.Name, ID: it.ID, ContextID: id, OwnerID: it.Spec.WorkspaceOwnerID})
	}
	return out, nil
}

// A pod's first seconds are not a verdict on the manager. A NetworkPolicy
// engine admits a new pod's address a little after the pod starts (measured:
// the first connection from a fresh pod was refused for about a minute under
// k3s's kube-router), and this job asks once, at once. So a failure to CONNECT
// is retried within a bounded budget. An HTTP answer, including a refusal
// (401, 5xx), is the manager speaking and is never retried: the job would
// rather fail than reclaim on a guess.
var (
	connectRetryBudget = 2 * time.Minute  //nolint:gochecknoglobals // retry policy, tests shrink it to avoid real waits
	connectRetryFirst  = 2 * time.Second  //nolint:gochecknoglobals // retry policy, tests shrink it to avoid real waits
	connectRetryMax    = 15 * time.Second //nolint:gochecknoglobals // retry policy, tests shrink it to avoid real waits
)

func (s *State) get(ctx context.Context) (*http.Response, error) {
	deadline := time.Now().Add(connectRetryBudget)
	delay := connectRetryFirst
	for {
		req, err := baseclient.NewJSONRequest(ctx, http.MethodGet, s.BaseURL+"/state/conversations", nil, s.Token)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := s.HTTP.Do(req)
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil || time.Now().Add(delay).After(deadline) {
			return nil, fmt.Errorf("GET /state/conversations: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("GET /state/conversations: %w", err)
		case <-time.After(delay):
		}
		delay = min(delay*2, connectRetryMax)
	}
}
