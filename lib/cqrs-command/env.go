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

// deliveryTTLEnv names the environment variable holding an outbound kind's
// delivery TTL — how long an adapter has, from acknowledging a message, to
// report it done before the transport fails it. False for a kind with none.
func deliveryTTLEnv(kind Kind) (string, bool) {
	switch kind {
	case KindOutStable:
		return "CHANNEL_DELIVERY_TTL_STABLE", true
	case KindOutEphemeral:
		return "CHANNEL_DELIVERY_TTL_EPHEMERAL", true
	case KindOutTopic:
		return "CHANNEL_DELIVERY_TTL_TOPIC", true
	case KindOutDeleteConversation:
		return "CHANNEL_DELIVERY_TTL_DELETE_CONVERSATION", true
	default:
		return "", false
	}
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
		env, ok := deliveryTTLEnv(inv[i].Kind)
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
