// gateway-telegram: the single getUpdates consumer for a bot token.
//
//	Telegram getUpdates ─▶ gateway-telegram ─▶ signal-telegram ─┬─ no topic ─▶ /signal/inbound (new request)
//	                                                            └─ topic    ─▶ /signal/inbound (reply, both ids)
//
// Why this process exists: Telegram serves exactly one update stream per bot
// token — a second concurrent getUpdates gets 409, and passing `offset`
// destructively confirms updates for every reader. So an origination (general
// surface) and a reply (forum topic) cannot each poll for themselves; one
// process must read the stream and fan it out.
//
// Its whole job, now, is forwarding every update — message and selection
// alike, topic or not — to signal-telegram alone (design D-h,
// channel-output-only). It no longer classifies by topic presence: that
// decision, and the reply lane it drives, moved to the signal adapter, which
// is also why channel-telegram receives nothing from this process any more.
// It forwards updates verbatim and holds no channel configuration: chat-id
// matching and approver filtering stay in the receiving adapter, against its
// own contract listing.
//
// It now ALSO holds the OUTBOUND half (chat-ops-broker-telegram-gateway):
// channel-telegram no longer keeps its own copy of the bot token to send
// with. Every Bot API call it makes — sendMessage, sendDocument, the forum
// topic lifecycle, setMyCommands — is relayed through this process' own
// POST /telegram/call/{method} (see call.go), so this is the SOLE holder of
// the bot credential, both directions. See gotchas.md, 2026-10-11.
//
// This is PLUMBING, not an adapter. It produces no signals, so it is not a
// SignalAdapter and has no served CR: the chart that renders the two real
// adapters also renders this Deployment and injects the two Service URLs it
// forwards to, because that chart is what knows them. It never contacts the
// manager — no contract client, no adapter token, no trust domain to be in.
//
// It persists nothing. The offset value is the router's (it makes the call),
// but storage is delegated downstream to channel-telegram, which already
// speaks the adapter state API. The router therefore needs no ServiceAccount
// token and no RBAC.
//
// Run single-instance (replicas 1 / Recreate). One Deployment per bot token
// makes that structural rather than bookkeeping: two routers on one token is
// the failure that costs the most debugging.
//
// Environment (all required except where noted):
//
//	TELEGRAM_API_BASE    optional: the Bot API root, default https://api.telegram.org
//	TELEGRAM_BOT_TOKEN   the bot to poll and send as; or AGENTOPS_CRED_<PREFIX>botToken
//	SIGNAL_TARGET        base URL of signal-telegram  (every update, new request and reply alike)
//	CHANNEL_TARGET       base URL of channel-telegram (offset persistence only — see D-h)
//	TELEGRAM_CALL_TOKEN  shared secret channel-telegram authenticates /telegram/call with
//	LISTEN_ADDR          optional: where /telegram/call is served, default :8080
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// config is everything this process needs, and it all arrives as env. There is
// no CR to read: forwarding targets are in-cluster Service URLs the chart
// renders, and the bot token is projected from the same Secret the Channel
// sends with.
type config struct {
	// SignalTarget receives EVERY update, message and selection alike,
	// topic or not — the router forwards all of it here now and nowhere
	// else (design D-h). signal-telegram is the one that splits a new
	// request from a reply, by topic presence.
	SignalTarget string
	// ChannelTarget is no longer an update target: the router keeps calling
	// it only to persist the router's own getUpdates offset, which is the
	// channel adapter's own cursor state and the one piece of continuity a
	// pure output channel still carries on the router's behalf.
	ChannelTarget string
	// Token is the bot whose stream this process owns, exclusively.
	Token string
	// APIBase is the Bot API root getUpdates is issued against. Optional:
	// absent is the real host, and a missing value is a normal configuration
	// rather than the misconfiguration the three above are.
	APIBase string
	// CallToken authenticates channel-telegram's calls to /telegram/call. See
	// call.go's validCallToken for why this leg, unlike the /updates push in
	// the other direction, needs one at all.
	CallToken string
	// ListenAddr is where /telegram/call is served.
	ListenAddr string
}

type router struct {
	cfg  config
	down *Downstream
	tg   *Telegram
}

// loadConfig reads the environment and fails loudly. A missing value is a
// misconfiguration that can never fix itself, so the process exits rather than
// idling: a crash-looping pod names the problem in `kubectl describe`, where an
// operator will actually see it.
func loadConfig() config {
	c := config{
		SignalTarget:  strings.TrimSuffix(os.Getenv("SIGNAL_TARGET"), "/"),
		ChannelTarget: strings.TrimSuffix(os.Getenv("CHANNEL_TARGET"), "/"),
		Token:         os.Getenv("TELEGRAM_BOT_TOKEN"),
		APIBase:       resolveAPIBase(),
		CallToken:     os.Getenv("TELEGRAM_CALL_TOKEN"),
		ListenAddr:    os.Getenv("LISTEN_ADDR"),
	}
	if c.ListenAddr == "" {
		c.ListenAddr = ":8080"
	}
	// The chart projects the bot Secret with a prefix; accept either the plain
	// name or exactly one projected AGENTOPS_CRED_*botToken.
	if c.Token == "" {
		for _, kv := range os.Environ() {
			k, v, ok := strings.Cut(kv, "=")
			if ok && strings.HasPrefix(k, "AGENTOPS_CRED_") && strings.HasSuffix(k, "botToken") && v != "" {
				c.Token = v
				break
			}
		}
	}
	var missing []string
	if c.Token == "" {
		missing = append(missing, "TELEGRAM_BOT_TOKEN (or a projected AGENTOPS_CRED_*botToken)")
	}
	if c.SignalTarget == "" {
		missing = append(missing, "SIGNAL_TARGET (base URL of the telegram signal adapter)")
	}
	if c.ChannelTarget == "" {
		missing = append(missing, "CHANNEL_TARGET (base URL of the telegram channel adapter)")
	}
	if c.CallToken == "" {
		missing = append(missing, "TELEGRAM_CALL_TOKEN (shared secret for POST /telegram/call)")
	}
	if len(missing) > 0 {
		log.Fatalf("gateway-telegram is misconfigured, missing: %s", strings.Join(missing, ", "))
	}
	return c
}

// baseContext supplies the parent for main's signal-derived context. A test
// swaps it to inject a context it can cancel directly, so it can call the
// real main() in-process and stop it exactly as a real SIGINT would —
// without sending any OS signal to the test process itself.
var baseContext = context.Background

func main() {
	cfg := loadConfig()
	r := &router{cfg: cfg, down: NewDownstream(), tg: NewTelegram(cfg.Token, cfg.APIBase)}

	ctx, stop := signal.NotifyContext(baseContext(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("gateway-telegram starting (signal=%s channel=%s listen=%s)",
		cfg.SignalTarget, cfg.ChannelTarget, cfg.ListenAddr)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /telegram/call/{method}", r.handleCall)
	srv := &http.Server{Addr: cfg.ListenAddr, Handler: mux}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("telegram call server: %v", err)
		}
	}()

	r.poll(ctx)
}

// poll is the single getUpdates consumer for this bot token: read the
// persisted offset once, then poll → forward → report the confirmed offset
// downstream.
func (r *router) poll(ctx context.Context) {
	offset := int64(-1) // -1 = not yet obtained
	for ctx.Err() == nil {
		if offset < 0 {
			next, ok := r.resolveOffset(ctx)
			if !ok {
				continue
			}
			offset = next
		}
		updates, ok := r.fetchUpdates(ctx, offset)
		if !ok {
			continue
		}
		offset = r.deliverUpdates(ctx, updates, offset)
	}
}

// resolveOffset reads the persisted offset once. A failure sleeps out the
// retry window and reports false, so poll's own loop simply tries again.
func (r *router) resolveOffset(ctx context.Context) (int64, bool) {
	raw, err := r.down.GetOffset(ctx, r.cfg.ChannelTarget)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("offset read: %v", err)
			sleepCtx(ctx, 5*time.Second)
		}
		return 0, false
	}
	offset, _ := strconv.ParseInt(raw, 10, 64)
	return offset, true
}

// fetchUpdates polls Telegram once, on the same retry shape as resolveOffset.
func (r *router) fetchUpdates(ctx context.Context, offset int64) ([]update, bool) {
	updates, err := r.tg.GetUpdates(ctx, offset)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("getUpdates: %v", err)
			sleepCtx(ctx, 5*time.Second)
		}
		return nil, false
	}
	return updates, true
}

// deliverUpdates routes each update and reports the confirmed offset
// downstream, returning the offset actually reached — which the caller
// resumes from on the next poll if reporting fails partway through the
// batch.
func (r *router) deliverUpdates(ctx context.Context, updates []update, offset int64) int64 {
	for _, upd := range updates {
		r.route(ctx, upd)
		offset = upd.UpdateID + 1
		// Report AFTER forwarding: a crash in between replays the batch,
		// which is harmless (signals collapse on fingerprint, and a
		// duplicate topic message is the same exposure the single-container
		// adapter had on restart). Losing an update would not be.
		if err := r.down.PutOffset(ctx, r.cfg.ChannelTarget, strconv.FormatInt(offset, 10)); err != nil {
			if ctx.Err() == nil {
				log.Printf("offset report: %v", err)
			}
			break
		}
	}
	return offset
}

// route forwards every message and every selection to signals/telegram,
// verbatim, and nowhere else (design D-h, channel-output-only). The router no
// longer classifies by topic presence — that decision, and the reply lane it
// drives, belongs to the signal adapter now, which is also the only reason
// channels/telegram no longer receives anything here.
//
// A SELECTION is acknowledged FIRST, on the message its control was attached
// to — Telegram spins the tapper's client until the bot answers, and the
// downstream result may take longer than they should watch a spinner for.
// The acknowledgement says nothing; what they see is the message that follows.
func (r *router) route(ctx context.Context, upd update) {
	if upd.CallbackID != "" {
		if err := r.tg.Acknowledge(ctx, upd.CallbackID); err != nil {
			// Already forwarded below regardless: a spinner that keeps turning
			// is a worse outcome than a dropped acknowledgement, but a dropped
			// SELECTION is worse than both.
			log.Printf("acknowledge selection on update %d: %v", upd.UpdateID, err)
		}
	}
	if err := r.down.Forward(ctx, r.cfg.SignalTarget, upd.Raw); err != nil {
		log.Printf("forward update %d: %v", upd.UpdateID, err)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
