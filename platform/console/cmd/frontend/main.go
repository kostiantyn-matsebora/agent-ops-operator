// frontend: the agent-ops console frontend — a small server that serves the
// browser bundle and proxies /api (the live stream included) to the console
// backend. It holds no credential and reaches nothing but the backend.
//
// Environment:
//
//	CONSOLE_BACKEND_URL  the console backend, absolute (default http://agentops-adapter-console:8080)
//	LISTEN_ADDR          where to listen (default :8080)
//	UI_DIR               a build without -tags embedui serves the SPA from here (default ui/dist)
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/webserve"
)

const (
	defaultBackendURL = "http://agentops-adapter-console:8080"
	defaultListenAddr = ":8080"
	shutdownGrace     = 5 * time.Second
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("%v", err)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run() error {
	backend, err := url.Parse(envOr("CONSOLE_BACKEND_URL", defaultBackendURL))
	if err != nil {
		return fmt.Errorf("CONSOLE_BACKEND_URL: %w", err)
	}
	h, err := webserve.NewFrontend(backend, webserve.UIHandler())
	if err != nil {
		return fmt.Errorf("compose frontend: %w", err)
	}
	addr := envOr("LISTEN_ADDR", defaultListenAddr)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv := core.HTTPServer(addr, h)
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Printf("agent-ops console frontend starting (listen=%s, backend=%s)", addr, backend.Redacted())
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("console frontend: %w", err)
	}
	return nil
}
