// Package conversations is the conversations module's composition: the
// conversations list and detail, the live transcript merged with the durable
// record, starting and replying, the batch and single-conversation actions and
// the composer's vocabulary. It offers another module the conversation counts it
// reads, and the channel adapter the one door ops are handed to.
package conversations

import (
	"fmt"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	signal "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/batch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/browse"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/lifecycle"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/receive"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/send"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/source"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/trigger"
)

// ID is the module's name: its registration, its route prefix and the key of
// console.modules.<id>.enabled.
const ID = "conversations"

const (
	version = "1.0.0"
	sdk     = "^1.0.0"
)

// Composed is what the module offers outside its own routes.
type Composed struct {
	// Counts is the conversation counts the topology reads its badges through.
	Counts contract.Counts
	// Receiver is where the channel adapter hands the ops the manager addressed to
	// the console channel.
	Receiver contract.OpReceiver
}

// Compose registers the module with the core. The submitter is the console's
// signal identity, composed by the caller: this module never builds another
// component. The commander is built here over the command credential.
func Compose(svc *core.Services, submitter signal.Submitter) (Composed, error) {
	cluster := source.NewCluster(svc.Cache)
	channels := source.NewChannels(svc.Settings)
	transcripts := source.NewTranscripts()
	vocabulary := source.NewVocabulary(svc.Manager)
	commander := NewCommander(svc.Config)

	br := browse.New(browse.Deps{
		Cluster: cluster, Transcripts: transcripts, Activity: source.NewActivity(svc.Activity), Channels: channels,
		Vocabulary: vocabulary, Originator: submitter, AdapterName: svc.Config.AdapterName, Kinds: core.Kinds,
	})
	snd := send.New(send.Deps{
		Cluster: cluster, Channels: channels, Readers: channels, Transcripts: transcripts,
		Submitter: submitter, Reads: commander, ReadTime: br.ReadTime,
	})
	bat := batch.New(cluster, channels, br, commander)
	life := lifecycle.New(cluster, channels, commander)

	prefix := "/api/" + ID + "/"
	err := svc.Registry.Register(core.Entry{
		ID: ID, Version: version, SDK: sdk,
		Permissions: []string{core.PermissionRead, core.PermissionWrite},
		Routes: []core.Route{
			read(http.MethodGet+" "+prefix+"{$}", trigger.List(br, channels)),
			read(http.MethodGet+" "+prefix+"sources", trigger.Sources(br)),
			read(http.MethodGet+" "+prefix+"vocabulary", trigger.VocabularyList(br)),
			read(http.MethodGet+" "+prefix+"channel-feed", trigger.ChannelFeed(br)),
			read(http.MethodGet+" "+prefix+"{name}", trigger.Detail(br, channels)),
			read(http.MethodGet+" "+prefix+"{name}/graph", trigger.Graph(br)),
			write(http.MethodPost+" "+prefix+"start", trigger.Start(snd)),
			// Registered beside the {name} routes they cannot collide with: closing and
			// deleting are batches over named conversations, not an action on one.
			// Reopen deliberately is NOT a batch: it re-materialises threads on every
			// bound channel, so it is a decision about one conversation.
			write(http.MethodPost+" "+prefix+"close", trigger.Close(bat)),
			write(http.MethodPost+" "+prefix+"delete", trigger.Delete(bat)),
			read(http.MethodPost+" "+prefix+"read", trigger.MarkRead(bat, channels, svc.Gate.RequireIdentity)),
			read(http.MethodPost+" "+prefix+"unread", trigger.MarkUnread(bat, channels, svc.Gate.RequireIdentity)),
			write(http.MethodPost+" "+prefix+"{name}/messages", trigger.Reply(snd)),
			write(http.MethodPost+" "+prefix+"{name}/reopen", trigger.Reopen(life)),
			write(http.MethodPost+" "+prefix+"{name}/reset-context", trigger.ResetContext(life)),
		},
	})
	if err != nil {
		return Composed{}, fmt.Errorf("compose %s: %w", ID, err)
	}
	// The two facts the shell and the list read to decide what to offer: whether a
	// conversation can be started at all, and whether a command can be attributed
	// and sent (it needs the command credential AND an identity to attribute to).
	svc.Gate.AddSessionFact(func(_ *http.Request, identity string) map[string]any {
		return map[string]any{
			"canOriginate": submitter.Available(),
			"canCommand":   commander.Available() && identity != "",
		}
	})
	svc.Stream.Add(trigger.Conversations(br, channels, cluster.Subscribe))
	svc.Stream.Add(trigger.Messages(transcripts.Subscribe))
	svc.Stream.Add(trigger.Vocabulary(vocabulary.Subscribe))
	return Composed{Counts: br, Receiver: receive.New(transcripts, vocabulary)}, nil
}

func read(pattern string, h http.Handler) core.Route {
	return core.Route{Pattern: pattern, Handler: h, Permission: core.PermissionRead}
}

func write(pattern string, h http.Handler) core.Route {
	return core.Route{Pattern: pattern, Handler: h, Permission: core.PermissionWrite}
}
