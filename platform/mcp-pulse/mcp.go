// The MCP protocol surface is lib/mcpserver's; this file wires this
// component's domain into it: the caller read from headers, the tool table
// and the client every tool closes over.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/mcpclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/mcpserver"
)

// serverName is the serverInfo name initialize reports.
const serverName = "agentops-pulse"

// caller is who presented this request: the bearer token read from the
// inbound Authorization header, which the runtime pod's own MCPConfig entry
// set from its OWN env (never a tool argument a model could pick on its own
// behalf — see main.go's doc comment). The server forwards it unchanged to
// Pulse and makes no judgement of its own about what it is scoped to.
type caller struct {
	Token string
}

func callerFromRequest(r *http.Request) caller {
	return caller{Token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
}

type server struct {
	client *mcpclient.Client
	mcp    mcpserver.Server[caller]
}

func newServer(pulseURL string) *server {
	client := mcpclient.New(pulseURL, "pulse")
	tools := make(map[string]mcpserver.ToolFunc[caller], len(toolImpls))
	for name, impl := range toolImpls {
		tools[name] = func(ctx context.Context, who caller, args json.RawMessage) (string, bool) {
			return impl(ctx, client, who, args)
		}
	}
	return &server{
		client: client,
		mcp: mcpserver.Server[caller]{
			Name:        serverName,
			Definitions: toolDefinitions,
			Tools:       tools,
			Caller:      callerFromRequest,
		},
	}
}

func (s *server) handler() http.Handler { return s.mcp.Handler() }
