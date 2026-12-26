package main

import (
	"context"
	"log"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// activityWindowSize is how many manager events the one activity feed keeps.
const activityWindowSize = 5000

// channelConfigWait bounds how long startup waits for the served Channel's
// config before composing modules from the defaults.
const channelConfigWait = 30 * time.Second

// backend is the composed console backend: the core, the shared feeds and the
// components. main reads configuration and opens the sources; everything else
// happens here, so a test can compose a backend over a fake source.
type backend struct {
	cfg      *core.Config
	server   *core.Server
	cache    *core.Cache
	activity *core.ActivityWindow
	manager  *core.Manager

	// receiver is the conversations module's op hand-over, nil until that module
	// is composed. The channel adapter reaches the module only through it, so
	// with none there is nobody to hand an op to and the adapter does not start:
	// an op consumed with no one to render it would be lost.
	receiver conversations.OpReceiver
}

// newBackend opens the core and composes every enabled module over src. The
// served Channel's config decides which modules are enabled, so it is read
// first; when the manager cannot answer in time the defaults (every module on)
// apply and the channel adapter's refresh loop adopts the config later.
func newBackend(ctx context.Context, cfg *core.Config, src core.Source) *backend {
	mgr := core.NewManager(cfg.ManagerURL, cfg.AdapterToken)
	activity := core.NewActivityWindow(mgr, activityWindowSize)
	cache := core.NewCache(src, append(append([]string{}, core.ConfigurableKinds...), core.InstallKinds...))
	server := core.NewServer(cfg, activity.Cursor)
	b := &backend{cfg: cfg, server: server, cache: cache, activity: activity, manager: mgr}

	b.adoptChannelConfig(ctx)
	// The one activity stream every module subscribes to: one upstream
	// connection however many browsers listen.
	server.Stream.Add(core.SubscribedFeed("activity", activity.Subscribe, nil))
	b.composeModules()
	return b
}

func (b *backend) adoptChannelConfig(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, channelConfigWait)
	defer cancel()
	cfg, found, err := core.LoadChannelConfig(ctx, b.manager, b.cfg.AdapterName)
	switch {
	case err != nil:
		log.Printf("channel config: %v; composing every module with the defaults", err)
	case !found:
		log.Printf("channel config: this adapter serves no Channel yet; composing every module with the defaults")
	default:
		b.server.Settings.Adopt(cfg)
	}
}

// start runs the sources and the components until ctx ends.
func (b *backend) start(ctx context.Context) {
	go b.cache.Run(ctx)
	go b.activity.Run(ctx)
	if b.receiver == nil {
		log.Printf("channel adapter: the conversations module is not composed, so the console channel is not served")
		return
	}
	go channel.New(b.cfg, b.server.Settings, b.receiver).Run(ctx)
}
