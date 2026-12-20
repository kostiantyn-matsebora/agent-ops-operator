package command

import (
	"os"
	"strings"
	"time"
)

// The standard environment variables for the hand-over delivery policy and
// the receipt-only adapters, identical in every application using this
// transport. Reading them is the transport's own plumbing, not an
// application's.
const (
	// EnvReceiptAdapters lists, comma separated, the adapters whose
	// acknowledgement is only their receipt of a message. The transport
	// consumes a message at that acknowledgement; every other adapter reports
	// done or failed within the delivery TTL its acknowledgement starts. An
	// explicitly empty value means none.
	EnvReceiptAdapters     = "CHANNEL_RECEIPT_ADAPTERS"
	defaultReceiptAdapters = "console"
)

// deliveryTTLEnvs maps each outbound kind to the environment variable holding
// its delivery TTL — how long an adapter has, from acknowledging a message, to
// report it done before the transport fails it.
var deliveryTTLEnvs = map[Kind]string{
	KindOutStable:             "CHANNEL_DELIVERY_TTL_STABLE",
	KindOutEphemeral:          "CHANNEL_DELIVERY_TTL_EPHEMERAL",
	KindOutTopic:              "CHANNEL_DELIVERY_TTL_TOPIC",
	KindOutDeleteConversation: "CHANNEL_DELIVERY_TTL_DELETE_CONVERSATION",
}

// InventoryFromEnv is DefaultInventory with each outbound kind's delivery TTL
// read from the environment. An unset or unparseable value keeps the declared
// default.
func InventoryFromEnv() []Declaration {
	inv := DefaultInventory()
	for i := range inv {
		if inv[i].Queue != OutFamily {
			continue
		}
		env, ok := deliveryTTLEnvs[inv[i].Kind]
		if !ok {
			continue
		}
		if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(env))); err == nil && d > 0 {
			inv[i].Policy.DeliveryTTL = d
		}
	}
	return inv
}

// ReceiptAdaptersFromEnv reads the receipt-only adapters, defaulting to
// "console" when the variable is absent. An explicitly empty value means none.
func ReceiptAdaptersFromEnv() []string {
	raw, ok := os.LookupEnv(EnvReceiptAdapters)
	if !ok {
		raw = defaultReceiptAdapters
	}
	var out []string
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}