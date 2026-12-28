package serve

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

type fakeUpstream struct {
	infos   []channelclient.ChannelInfo
	reports []string
}

func (f *fakeUpstream) Channels(context.Context, string) ([]channelclient.ChannelInfo, error) {
	return f.infos, nil
}

func (f *fakeUpstream) ReportStatus(_ context.Context, channel string, ready bool, reason, _ string) error {
	f.reports = append(f.reports, channel+":"+reason)
	_ = ready
	return nil
}

func TestRefreshAdoptsTheFirstValidConfigAndReportsOncePerChange(t *testing.T) {
	up := &fakeUpstream{infos: []channelclient.ChannelInfo{
		{Name: "bad", Config: json.RawMessage(`{`)},
		{Name: "console", Config: json.RawMessage(`{"displayName":"Ops","writeEnabled":false}`)},
	}}
	settings := core.NewSettings(&core.Config{WriteEnabled: true})
	r := New("console", up, settings)
	if r.Serving() {
		t.Fatal("serving before any refresh")
	}
	r.Refresh(context.Background())
	r.Refresh(context.Background())

	if !r.Serving() || settings.Channel().DisplayName != "Ops" || settings.WritesAllowed() {
		t.Fatalf("settings not adopted: %+v", settings.Channel())
	}
	want := []string{"bad:InvalidConfig", "console:AdapterReady"}
	if len(up.reports) != 2 || up.reports[0] != want[0] || up.reports[1] != want[1] {
		t.Fatalf("reports = %v, want %v once each", up.reports, want)
	}
}

func TestRefreshWithNoChannelsIsNotServing(t *testing.T) {
	r := New("console", &fakeUpstream{}, core.NewSettings(&core.Config{}))
	r.Refresh(context.Background())
	if r.Serving() {
		t.Fatal("serving with no channel")
	}
}
