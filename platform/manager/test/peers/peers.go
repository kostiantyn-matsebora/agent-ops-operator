// Package peers composes the modules a conversation reaches over their
// contracts — channels, runtimes and wiring — over one memory-bus host, for a
// test of the conversations module or of a caller of it. A test names the
// collaborators it needs (its fake client, its op queue, its stores) and gets
// back the processors a conversations handler is wired to.
package peers

import (
	"context"
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

// Config is what the peer modules are given. Client falls back to Reader when
// it is a client.Client.
type Config struct {
	Reader        client.Reader
	Client        client.Client
	Namespaces    kernel.Namespaces
	Ops           *channelshandler.OpQueue
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	Inputs        *inputqueue.Queue
	Runtime       runtimes.Config
	MasterToken   string
	Recorder      record.EventRecorder
	DrainEnabled  bool
	// Scheme and Registry are the channels module's, for a harness that drives
	// its adapter reconcilers; nil in a test that does not.
	Scheme   *runtime.Scheme
	Registry *channelshandler.Registry
	// SkipWiring leaves the wiring module off, for a harness that registered it
	// on these processors already.
	SkipWiring bool
}

// Wire composes the three peer modules over a host of their own and returns
// the processors a conversations handler reaches them through.
func Wire(t *testing.T, c Config) (*command.Processor, *query.Processor) {
	t.Helper()
	h := modtest.New(t)
	for _, e := range entries(c) {
		h.Compose(e.name, e.entry)
	}
	return h.Env().Commands, h.Env().Queries
}

// Compose is Wire without a test: the peer modules over processors of their
// own, for a suite-level harness that builds its reconcilers outside a test
// function. It panics on a composition error.
func Compose(c Config) (*command.Processor, *query.Processor) {
	cmds, queries := command.NewProcessor(nil), query.NewProcessor()
	if err := Install(module.Env{Commands: cmds, Queries: queries}, c); err != nil {
		panic(err)
	}
	return cmds, queries
}

// Register composes the three peer modules onto processors the test already
// holds, for a harness that registers its own conversations handlers beside
// them. Their triggers are not run.
func Register(t *testing.T, env module.Env, c Config) {
	t.Helper()
	if err := Install(env, c); err != nil {
		t.Fatal(err)
	}
}

// Install is Register without a test, for a harness built outside one.
func Install(env module.Env, c Config) error {
	for _, e := range entries(c) {
		if _, err := e.entry(env); err != nil {
			return fmt.Errorf("compose module %q: %w", e.name, err)
		}
	}
	return nil
}

type namedEntry struct {
	name  kernel.ModuleName
	entry module.Entry
}

func entries(c Config) []namedEntry {
	cl := c.Client
	if cl == nil {
		cl, _ = c.Reader.(client.Client)
	}
	out := []namedEntry{
		{channels.Name, channels.Entry(channels.Deps{
			Client: cl, Reader: c.Reader, Namespaces: c.Namespaces, Ops: c.Ops,
			Conversations: c.Conversations, Runs: c.Runs, Blobs: c.Blobs, Inputs: c.Inputs,
			Scheme: c.Scheme, Registry: c.Registry,
			PipelineName: func(ctx context.Context, conv *state.ConversationRecord) string {
				if p := claimants.PipelineForConversation(ctx, c.Reader, c.Namespaces.Control, conv); p != nil {
					return p.Name
				}
				return ""
			},
		})},
		{runtimes.Name, runtimes.Entry(runtimes.Deps{
			Reader: c.Reader, Namespaces: c.Namespaces, Conversations: c.Conversations, Runtime: c.Runtime,
			MasterToken: c.MasterToken, Client: cl, Recorder: c.Recorder, Inputs: c.Inputs, DrainEnabled: c.DrainEnabled,
		})},
	}
	if !c.SkipWiring {
		out = append(out, namedEntry{wiring.Name, wiring.Entry(wiring.Deps{
			Client: cl, Reader: c.Reader, Namespaces: c.Namespaces, WorkspaceLayout: runtimes.WorkspaceLayoutProblem,
		})})
	}
	return out
}
