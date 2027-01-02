package main

import (
	"context"
	"log"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// channelConfigWait bounds how long startup waits for the served Channel's
// config before composing modules from the defaults.
const channelConfigWait = 30 * time.Second

// backend is the composed console backend: the core, the shared feeds and the
// components. main reads configuration and opens the sources; everything else
// happens here, so a test can compose a backend over a fake source.
type backend struct {
	svc *core.Services

	// receiver is the conversations module's op hand-over, nil until that module
	// is composed. The channel adapter always runs — it must acknowledge ops and
	// report the Channel Ready even with no conversations module — and with no
	// receiver it hands each op to absentReceiver, which refuses it. The op is
	// still acknowledged (the manager keeps nothing to redeliver), so nothing
	// strands, and the console simply renders no transcript.
	receiver conversations.OpReceiver
}

// absentReceiver stands in for a conversations module that is not composed.
// ReceiveOp refuses with the absent-module error, which the adapter logs and
// still acknowledges; NoteVocabularyRevision has no subscriber to wake.
type absentReceiver struct{}

func (absentReceiver) ReceiveOp(context.Context, conversations.Op) error {
	return core.Absent("conversations")
}
func (absentReceiver) NoteVocabularyRevision(string) {}

// newBackend opens the core and composes every enabled module over src. The
// served Channel's config decides which modules are enabled, so it is read
// first; when the manager cannot answer in time the defaults (every module on)
// apply and the channel adapter's refresh loop adopts the config later. A module
// that refuses to compose fails the start: a half-built console would serve
// routes whose siblings are missing.
func newBackend(ctx context.Context, cfg *core.Config, src core.Source) (*backend, error) {
	b := &backend{svc: core.NewServices(cfg, src)}
	b.adoptChannelConfig(ctx)
	if err := b.composeModules(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *backend) adoptChannelConfig(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, channelConfigWait)
	defer cancel()
	cfg, found, err := core.LoadChannelConfig(ctx, b.svc.Manager, b.svc.Config.AdapterName)
	switch {
	case err != nil:
		log.Printf("channel config: %v; composing every module with the defaults", err)
	case !found:
		log.Printf("channel config: this adapter serves no Channel yet; composing every module with the defaults")
	default:
		b.svc.Settings.Adopt(cfg)
	}
}

// start runs the sources and the components until ctx ends.
func (b *backend) start(ctx context.Context) {
	go b.svc.Cache.Run(ctx)
	go b.svc.Activity.Run(ctx)
	go b.svc.Trace.Run(ctx)
	receiver := b.receiver
	if receiver == nil {
		log.Printf("channel adapter: the conversations module is not composed; ops are acknowledged and refused, no transcript is rendered")
		receiver = absentReceiver{}
	}
	go channel.New(b.svc.Config, b.svc.Settings, receiver).Run(ctx)
}
