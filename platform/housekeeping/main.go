// housekeeping reclaims what a deleted conversation leaves on disk: its
// workspace directory and its session transcripts.
//
// It exists as its own workload for one reason — THE MANAGER MOUNTS NO
// PERSISTENT VOLUME, by invariant, and mounting the claim ROOT is exactly the
// reach subPath isolation denies runtime pods. So the etcd half of the
// lifecycle (autoclose, autodelete) stays in the manager, and only the disk
// half lives here.
//
// It runs once and exits: a CronJob, not a daemon. It performs NO Kubernetes
// writes — it reads conversations to decide what is an orphan, and nothing else.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/stateclient"
)

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && v >= 0 {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key))); err == nil && d > 0 {
		return d
	}
	return def
}

// Defaults and bounds, named so the chart's knobs and this file agree.
const (
	defaultMaxDeletions = 50
	defaultSessionGrace = 7 * 24 * time.Hour
	runTimeout          = 15 * time.Minute
)

func main() {
	namespace := env("POD_NAMESPACE", "")
	if namespace == "" {
		log.Fatal("POD_NAMESPACE is required")
	}
	opts := Options{
		DryRun:       envBool("DRY_RUN", true), // safe by default; the chart decides
		MaxDeletions: envInt("MAX_DELETIONS", defaultMaxDeletions),
		SessionGrace: envDuration("SESSION_GRACE", defaultSessionGrace),
	}
	workspaceRoot := env("WORKSPACE_ROOT", "")
	sessionsRoot := env("SESSIONS_ROOT", "")

	managerURL := env("MANAGER_URL", "")
	if managerURL == "" {
		log.Fatal("MANAGER_URL is required")
	}
	stateReadToken := env("STATE_READ_TOKEN", "")
	if stateReadToken == "" {
		log.Fatal("STATE_READ_TOKEN is required")
	}
	lister := stateclient.NewState(managerURL, stateReadToken)

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)

	if opts.DryRun {
		log.Print("DRY RUN — nothing will be removed")
	}
	failed := runJobs(ctx, lister, opts, workspaceRoot, sessionsRoot)
	cancel() // released before os.Exit, which would skip a deferred call
	if failed {
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "housekeeping complete")
}

// runJobs reclaims workspaces then sessions and reports whether either failed.
func runJobs(ctx context.Context, lister Lister, opts Options, workspaceRoot, sessionsRoot string) bool {
	var failed bool
	for _, job := range []struct {
		name string
		root string
		run  func(context.Context, string, Lister, Options) (Report, error)
	}{
		{"workspaces", workspaceRoot, ReclaimWorkspaces},
		{"sessions", sessionsRoot, ReclaimSessions},
	} {
		if job.root == "" {
			log.Printf("%s: no root configured, skipping", job.name)
			continue
		}
		rep, err := job.run(ctx, job.root, lister, opts)
		if err != nil {
			// Report and carry on: one half failing must not stop the other,
			// and a partial reclaim is fine — an orphan missed now is reclaimed
			// on the next run.
			log.Printf("%s: %v", job.name, err)
			failed = true
		}
		log.Print(rep.String())
	}
	return failed
}
