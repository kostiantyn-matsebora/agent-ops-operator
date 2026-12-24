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
const serverName = "agentops-coordinate"

// caller is who presented this request, read from the headers the runtime
// pod's own MCPConfig entry sets from ITS OWN env (never from a tool
// argument a model could pick on its own behalf — see main.go's doc
// comment). Exactly one of Conversation/Channel is normally set; the server
// forwards whichever it has and lets the manager decide the rest.
type caller struct {
	Token        string
	Conversation string
	Channel      string
}

func callerFromRequest(r *http.Request) caller {
	return caller{
		Token:        strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
		Conversation: r.Header.Get("X-Aops-Conversation"),
		Channel:      r.Header.Get("X-Aops-Channel"),
	}
}

type server struct {
	client *mcpclient.Client
	mcp    mcpserver.Server[caller]
}

func newServer(managerURL string) *server {
	client := mcpclient.New(managerURL, "manager")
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
