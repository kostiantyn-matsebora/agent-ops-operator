// Package serve keeps the console channel adapter's served-channel list current:
// it re-reads the channels the manager says this adapter serves, adopts the
// first one's config into the core's settings and reports each channel Ready, or
// InvalidConfig with the reason.
package serve

import (
	"context"
	"log"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

// Reason strings reported on a channel's Ready condition.
const (
	reasonReady         = "AdapterReady"
	reasonInvalidConfig = "InvalidConfig"
	messageReady        = "served by the agent-ops console"

	reportedOK = "ok"
)

// Upstream is what the refresher needs of the manager.
type Upstream interface {
	Channels(ctx context.Context, adapter string) ([]channelclient.ChannelInfo, error)
	ReportStatus(ctx context.Context, channel string, ready bool, reason, message string) error
}

// Refresher re-reads the served channels.
type Refresher struct {
	adapter  string
	upstream Upstream
	settings *core.Settings

	mu       sync.Mutex
	reported map[string]string // channel -> "ok" or the last problem reported
	serving  bool
}

// New builds the refresher.
func New(adapter string, upstream Upstream, settings *core.Settings) *Refresher {
	return &Refresher{adapter: adapter, upstream: upstream, settings: settings, reported: map[string]string{}}
}

// Serving reports whether at least one channel has resolved. The caller retries
// fast until it does: the pod starts at about the moment the Channel is created,
// so the first listing may legitimately come back empty.
func (r *Refresher) Serving() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.serving
}

// Refresh reads the channel list once. The first channel with a valid config
// becomes the settings' config; a channel with an invalid one is reported and
// skipped.
func (r *Refresher) Refresh(ctx context.Context) {
	infos, err := r.upstream.Channels(ctx, r.adapter)
	if err != nil {
		log.Printf("list channels: %v", err)
		return
	}
	adopted := false
	var names []string
	for _, info := range infos {
		cfg, err := core.ParseChannelConfig(info.Config)
		if err != nil {
			r.report(ctx, info.Name, condition{reason: reasonInvalidConfig, message: err.Error()})
			continue
		}
		r.report(ctx, info.Name, condition{ready: true, reason: reasonReady, message: messageReady})
		names = append(names, info.Name)
		if !adopted {
			r.settings.Adopt(cfg)
			adopted = true
		}
	}
	r.settings.AdoptChannels(names)
	r.mu.Lock()
	r.serving = len(names) > 0
	r.mu.Unlock()
}

// condition is a channel's Ready condition as reported to the manager.
type condition struct {
	ready           bool
	reason, message string
}

// key identifies the condition for change detection: a ready channel reads the
// same however often it is reported, a problem by its message.
func (c condition) key() string {
	if c.ready {
		return reportedOK
	}
	return c.message
}

// report tells the manager a channel's state once per change, not every refresh.
func (r *Refresher) report(ctx context.Context, channel string, c condition) {
	r.mu.Lock()
	last := r.reported[channel]
	r.mu.Unlock()
	if last == c.key() {
		return
	}
	if err := r.upstream.ReportStatus(ctx, channel, c.ready, c.reason, c.message); err != nil {
		log.Printf("report status of channel %s: %v", channel, err)
		return // retried on the next refresh, since nothing was recorded
	}
	r.mu.Lock()
	r.reported[channel] = c.key()
	r.mu.Unlock()
}
