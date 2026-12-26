package core

import (
	"context"
	"net/http"
	"net/url"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// Manager is the BFF core's one client for the operator's HTTP API. It embeds
// the shared library client (transport, bearer token, retry on a refused
// dial); every component reaches the manager through a `source` that wraps one
// of these, never by building its own. Which credential it carries is the
// caller's choice: the channel identity, the signal identity or the command
// credential are three Managers over one BaseURL and one HTTP client.
type Manager struct {
	*channelclient.Manager
}

// NewManager builds a client for the manager at baseURL, authenticating with
// token.
func NewManager(baseURL, token string) *Manager {
	return &Manager{Manager: channelclient.NewManager(baseURL, token)}
}

// WithTokenFunc returns a sibling client over the same BaseURL and HTTP
// transport whose credential is read fresh on every request. The command
// credential is discovered after the process starts, so it cannot be fixed at
// construction.
func (m *Manager) WithTokenFunc(token func() string) *Manager {
	return &Manager{Manager: &channelclient.Manager{BaseURL: m.BaseURL, HTTP: m.HTTP, TokenFunc: token}}
}

// Status reads the manager's own runtime state (GET /status): the slots, the
// delivery queues and the cooldowns, which exist in no Kubernetes object.
func (m *Manager) Status(ctx context.Context) (*kernel.ManagerStatus, error) {
	var out kernel.ManagerStatus
	if _, err := m.Do(ctx, http.MethodGet, "/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Resolved reads a pipeline's authoritative capability resolution, which the
// console renders verbatim instead of recomputing.
func (m *Manager) Resolved(ctx context.Context, pipeline string) (*kernel.ResolvedCapabilities, error) {
	var out kernel.ResolvedCapabilities
	if _, err := m.Do(ctx, http.MethodGet, "/pipelines/"+url.PathEscape(pipeline)+"/resolved", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
