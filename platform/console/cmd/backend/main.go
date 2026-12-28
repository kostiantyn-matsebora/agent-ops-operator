// backend: the agent-ops console backend — the BFF core, the console's channel
// adapter and signal adapter, and the modules the install enables. It embeds no
// browser bundle: the frontend image serves that and proxies /api here.
//
// It fans in sources the browser must never touch directly:
//
//	config:   Kubernetes list/watch, agentops.dev kinds (own SA, read-only)
//	install:  Kubernetes list/watch, deployments + pods (images, readiness)
//	state:    the manager's /state/* read surface (conversations, signals)
//	traffic:  one SSE connection to the manager's GET /activity/stream
//	outbound: the manager's GET /channel/ops/stream  ->  the conversations module
//	inbound:  a message typed in the UI              ->  POST /signal/inbound
//
// There is NO write path to the Kubernetes API in this module at all: the one
// Kubernetes type a component receives has Get, List and Watch and nothing else.
// The only writes anywhere go to the manager.
//
// Environment: see internal/core/config.go.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

const shutdownGrace = 5 * time.Second

func main() {
	if err := run(); err != nil {
		log.Fatalf("%v", err)
	}
}

// run reads configuration, composes the backend and serves until a signal ends
// it. It returns instead of exiting so its deferred cleanup always runs.
func run() error {
	cfg, err := core.LoadConfig()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	src, err := openSources(cfg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	b, err := newBackend(ctx, cfg, src)
	if err != nil {
		return fmt.Errorf("compose modules: %w", err)
	}
	log.Printf("agent-ops console backend starting (adapter=%s, namespace=%s, listen=%s, modules=%d)",
		cfg.AdapterName, cfg.Namespace, cfg.ListenAddr, len(b.svc.Registry.List().Modules))
	b.start(ctx)

	srv := core.HTTPServer(cfg.ListenAddr, b.svc.Handler())
	go func() {
		<-ctx.Done()
		// The grace period outlives the signal that ended ctx, so it must not
		// inherit its cancellation.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("console backend: %w", err)
	}
	return nil
}

// openSources builds the one read-only source every component reads through:
// the Kubernetes API for configuration and install facts, the manager's state
// surface for conversations and signals.
func openSources(cfg *core.Config) (core.Source, error) {
	kube, err := core.NewInClusterKube(cfg.Namespace)
	if err != nil {
		// Without API access the backend has nothing to show — failing at
		// startup names the missing grant instead of serving empty pages.
		return nil, errors.New("kubernetes access: " + err.Error() +
			" (ChannelAdapter needs kubernetesAccess: true and a chart-granted read-only Role)")
	}
	// Built unconditionally, even when ConversationsNamespace equals Namespace:
	// a single-namespace release is two equal values, never a branch on whether
	// they differ. Pods are the ONE kind read from this second client.
	conversationsKube, err := core.NewInClusterKube(cfg.ConversationsNamespace)
	if err != nil {
		return nil, errors.New("kubernetes access (conversations namespace): " + err.Error())
	}
	return core.NewCompositeSource(core.NewPodsAcrossNamespaces(kube, conversationsKube), core.NewStateSource(cfg)), nil
}
