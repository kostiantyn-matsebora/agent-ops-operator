package command

import (
	"testing"
	"time"
)

func TestReceiptAdaptersFromEnvDefaultsToTheConsoleAndAnEmptyValueMeansNone(t *testing.T) {
	t.Setenv(EnvReceiptAdapters, "")
	if got := ReceiptAdaptersFromEnv(); len(got) != 0 {
		t.Fatalf("an empty value must mean none, got %v", got)
	}
	t.Setenv(EnvReceiptAdapters, "console, mobile ,")
	if got := join(ReceiptAdaptersFromEnv()); got != "console|mobile" {
		t.Fatalf("got %q", got)
	}
}

func TestDeliveryTTLsAreDeclaredAndReadFromTheEnvironment(t *testing.T) {
	want := map[Kind]time.Duration{
		KindOutStable: 10 * time.Minute, KindOutEphemeral: 2 * time.Minute,
		KindOutTopic: 5 * time.Minute, KindOutDeleteConversation: 5 * time.Minute,
	}
	ttls := func() map[Kind]time.Duration {
		got := map[Kind]time.Duration{}
		for _, d := range InventoryFromEnv() {
			if d.Queue == OutFamily {
				got[d.Kind] = d.Policy.DeliveryTTL
			}
		}
		return got
	}
	for kind, d := range want {
		if got := ttls()[kind]; got != d {
			t.Errorf("%s delivery TTL = %s, want %s", kind, got, d)
		}
	}
	t.Setenv("CHANNEL_DELIVERY_TTL_TOPIC", "90s")
	if got := ttls()[KindOutTopic]; got != 90*time.Second {
		t.Errorf("an override must apply, got %s", got)
	}
	if got := ttls()[KindOutStable]; got != 10*time.Minute {
		t.Errorf("an override of one kind must not move another, got %s", got)
	}
}

func join(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += "|"
		}
		out += x
	}
	return out
}