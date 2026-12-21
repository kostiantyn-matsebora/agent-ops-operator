// signal-pulse: webhook-receiving signal adapter for Pulse
// (rcourtman/pulse, monitors Proxmox/Docker/K8s/TrueNAS). Serves
// SignalSources whose spec.adapter names its SignalAdapter CR
// (ADAPTER_NAME, injected by the reconciler = the CR name) against the
// operator's signal contract:
//
//	webhook:  POST /webhook/{source}   (LISTEN_ADDR, default :8080; 1 MiB cap)
//	sources:  GET /signal/sources?adapter=<ADAPTER_NAME> (15s poll)
//	push:     POST /signal/inbound     (normalized; alert lane)
//
// Registration reads the served source's OWN spec.config.baseUrl and
// credentialsSecretRef (register.go) on every registryLoop poll tick — this
// bundle ships exactly one default source, so there is no generalized,
// hand-authored-source registration path to build, but the SignalAdapter
// CRD has no pod-env passthrough, so the source's own config/credential is
// the only delivery mechanism that actually reaches this pod (see
// register.go's doc comment). The adapter calls Pulse's own
// POST /api/notifications/webhooks to create or repair a Generic webhook
// receiver pointing at its own /webhook/<source> endpoint. The webhook is
// served regardless of registration outcome — an unregistered sender means
// no alerts arrive, not that the endpoint refuses them.
//
// payload.go owns both the registered Go-template payload body and the
// parser that decodes it on receipt, so the two halves cannot drift apart.
// signature.go verifies HMAC-SHA256 over timestamp + "." + body
// (X-Pulse-Timestamp / X-Pulse-Signature) when a source's credential
// carries a signing secret; unsigned mode accepts anything, parity with
// signals/alertmanager's opt-in-per-source credential posture.
//
// Environment: MANAGER_URL, ADAPTER_TOKEN, ADAPTER_NAME (default "pulse" —
// in-cluster the reconciler injects the SignalAdapter CR name), LISTEN_ADDR
// (default ":8080") — all reconciler-injected, contract parity with every
// other signal adapter. No Pulse-specific env, and no connectivity
// information of the adapter's own either (same posture as
// channels/telegram and signals/ha) — the delivery URL registered with
// Pulse rides the served SignalSource itself (register.go), the same as
// its base URL.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/managerclient"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// sanitizeLogText strips CR/LF before a value reaches a log line, so a
// manager response or a source name cannot forge a second line (the
// analyzer's S5145 recognizes chained ReplaceAll, not %q).
func sanitizeLogText(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", "_"), "\r", "_")
}

// sourceState is what this adapter caches per served source between
// registryLoop poll ticks: the resolved signing secret ("" = unsigned mode)
// and the resolved correlationStrategy (always one of
// normalizeCorrelationStrategy's two canonical values) initiationID derives
// this source's signals with. Both are resolved once per tick by
// reconcileRegistration, never re-derived per webhook request.
type sourceState struct {
	signingSecret       string
	correlationStrategy string
}

type adapter struct {
	mgr        *managerclient.Manager
	sourceType string // ADAPTER_NAME
	listen     string

	mu sync.Mutex
	// sources maps each served source name to its resolved sourceState —
	// resolved fresh every registryLoop poll tick from that source's own
	// spec.config/credentialsSecretRef, never cached longer than one
	// refresh cycle.
	sources  map[string]sourceState
	reported map[string]string
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("missing required env %s", key)
	}
	return v
}

// baseContext supplies the parent for main's signal-derived context. A test
// swaps it to inject a context it can cancel directly, so it can call the
// real main() in-process and stop it exactly as a real SIGTERM would —
// without sending any OS signal that could also reach other tests sharing
// this process.
var baseContext = context.Background

// envOr reads an env var, falling back to def when unset — split out from
// main() so the defaulting itself is a plain unit test, never exercised
// only by binding a real port.
func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	sourceType := envOr("ADAPTER_NAME", "pulse")
	listen := envOr("LISTEN_ADDR", ":8080")
	a := &adapter{
		mgr:        managerclient.NewManager(mustEnv("MANAGER_URL"), mustEnv("ADAPTER_TOKEN")),
		sourceType: sourceType,
		listen:     listen,
		sources:    map[string]sourceState{},
		reported:   map[string]string{},
	}
	ctx, stop := signal.NotifyContext(baseContext(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("signal-pulse adapter starting (adapter=%s, listen=%s)", sourceType, listen)

	go a.registryLoop(ctx)

	srv := &http.Server{Addr: listen, Handler: a.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("webhook server: %v", err)
	}
}

// registryLoop keeps the served-source map fresh (cron-adapter pattern) and
// reconciles each source's Pulse registration on the same tick, so a source
// unclaimed or deleted stops being accepted within one poll interval, a
// newly wired one starts being accepted within the same window, and a
// rotated token or a Pulse outage heals without a pod restart.
func (a *adapter) registryLoop(ctx context.Context) {
	for ctx.Err() == nil {
		a.refreshSources(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(15 * time.Second):
		}
	}
}

func (a *adapter) refreshSources(ctx context.Context) {
	infos, err := a.mgr.Sources(ctx, a.sourceType)
	if err != nil {
		log.Printf("list sources: %q", sanitizeLogText(err.Error()))
		return
	}
	a.pruneReported(infos)
	next := map[string]sourceState{}
	for _, info := range infos {
		secret, strategy := a.reconcileRegistration(ctx, info)
		next[info.Name] = sourceState{signingSecret: secret, correlationStrategy: strategy}
	}
	a.mu.Lock()
	a.sources = next
	a.mu.Unlock()
}

// pruneReported drops the last-reported status of every source the manager no
// longer serves, mirroring signals/cron's. Without it a deleted source's entry
// outlives the object, so a recreation under the same name reaching the same
// reason and message would match the stale entry and never get its Ready
// condition — and the map would grow with every source ever seen.
func (a *adapter) pruneReported(infos []managerclient.SourceInfo) {
	served := make(map[string]struct{}, len(infos))
	for _, info := range infos {
		served[info.Name] = struct{}{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for name := range a.reported {
		if _, ok := served[name]; !ok {
			delete(a.reported, name)
		}
	}
}

// served reports whether a source name is currently listed by the manager,
// the signing secret to verify its inbound webhooks against ("" = unsigned
// mode), and the resolved correlationStrategy to derive its initiationId
// with.
func (a *adapter) served(name string) (signingSecret, correlationStrategy string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state, ok := a.sources[name]
	return state.signingSecret, state.correlationStrategy, ok
}

// servedName returns the manager-listed spelling of a served source, so a log
// line carries the registry's own value rather than the caller's path segment.
func (a *adapter) servedName(name string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k := range a.sources {
		if k == name {
			return k
		}
	}
	return ""
}

// report publishes a source's Ready state, skipping unchanged repeats so the
// registration loop does not spam the status endpoint every tick.
func (a *adapter) report(ctx context.Context, source, reason, message string) {
	key := reason + "|" + message
	a.mu.Lock()
	unchanged := a.reported[source] == key
	a.mu.Unlock()
	if unchanged {
		return
	}
	if err := a.mgr.ReportStatus(ctx, source, true, reason, message); err != nil {
		log.Printf("report status %q: %q", sanitizeLogText(source), sanitizeLogText(err.Error()))
		return
	}
	a.mu.Lock()
	a.reported[source] = key
	a.mu.Unlock()
}

func (a *adapter) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /webhook/{source}", a.handleWebhook)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func (a *adapter) handleWebhook(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("source")
	signingSecret, correlationStrategy, served := a.served(name)
	if !served {
		// a retried Pulse delivery covers the source-poll lag
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("unknown or unserved source %q", name)})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "read body"})
		return
	}

	// signature verification is gated on a configured signing secret —
	// unsigned mode (no secret) accepts anything, matching
	// signals/alertmanager's opt-in-per-source credential posture.
	if signingSecret != "" {
		if !verifySignature(signingSecret, r.Header.Get("X-Pulse-Timestamp"), r.Header.Get("X-Pulse-Signature"), body, time.Now()) {
			writeJSON(w, 401, map[string]string{"error": "invalid or missing signature"})
			return
		}
	}

	event, err := parsePulseEvent(body)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid Pulse webhook JSON"})
		return
	}

	signals := normalize(event, correlationStrategy, bodyDigest(body))
	if len(signals) == 0 {
		writeJSON(w, 200, map[string]any{"queued": 0, "reason": "not a firing alert"})
		return
	}
	res, err := a.mgr.Inbound(r.Context(), name, signals)
	if err != nil {
		// the registry's own spelling, never the caller's path segment, so it cannot forge log lines.
		log.Printf("inbound %q: %q", sanitizeLogText(a.servedName(name)), sanitizeLogText(err.Error()))
		writeJSON(w, 502, map[string]string{"error": "manager rejected the signals"})
		return
	}
	writeJSON(w, 200, res)
}

// bodyDigest returns the hex SHA-256 of a verified webhook body.
func bodyDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// normalize converts one parsed Pulse event into contract signals, deriving
// initiationId per the served source's resolved correlationStrategy. Only
// "alert" (firing) events produce one — "resolved" produces none, so Pulse
// sees a 2xx and does not retry, but nothing is pushed (pulse-signal-adapter
// spec, "Firing alerts normalize into the signal contract, resolved alerts
// do not"). Correlation is minted here, as the initiationId; cooldown,
// routing and recurrence are the manager's.
//
// digest is the SHA-256 of the verified request body: Pulse retries a failed
// delivery with the identical body, so the signalId repeats on a retry and
// differs for any other message. No time bucket (decided).
func normalize(e pulseEvent, strategy, digest string) []managerclient.Signal {
	if e.Event != "alert" {
		return nil
	}
	// The title is the alert's own message — the human-readable sentence a
	// person would recognize the incident by — never the bare resource name:
	// resource/resourceType/severity/node are already carried as labels
	// below, so repeating one as the title would only waste the
	// conversation name's three-word budget (namewords.Words) on an
	// identifier instead of the thing that actually happened. Severity
	// stays OUT for the same reason the console's signal card drops a label
	// row whose value already appears as a bare word in the title
	// (platform/console/manager.go's labelRows, TestSignalCardIsStructured).
	// A resource with no message (Pulse sends one for every alert, but
	// nothing in the contract requires it) falls back to the resource name
	// rather than opening every such conversation with the same bare "🔍".
	title := "🔍 " + e.Message
	if e.Message == "" {
		title = "🔍 " + e.Resource
	}
	payloadJSON, _ := json.MarshalIndent(e, "", "  ")
	return []managerclient.Signal{{
		InitiationID: e.initiationID(strategy),
		SignalID:     "pulse:" + digest,
		Labels: map[string]string{
			"resource": e.Resource, "resourceType": e.ResourceType,
			"severity": e.Severity, "node": e.Node,
		},
		Title:   title,
		Payload: string(payloadJSON),
	}}
}
