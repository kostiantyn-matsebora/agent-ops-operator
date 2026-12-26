package core

import "github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"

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
