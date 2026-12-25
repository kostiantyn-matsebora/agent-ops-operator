package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

// envIntNonNegative is envInt for a knob where zero is a real setting: an
// unparseable or negative value falls back to def, zero is kept.
func envIntNonNegative(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v >= 0 {
		return v
	}
	return def
}

// envBool reads an explicit opt-in. Anything that is not a recognised true
// value is false: both retention flags are destructive in their own way, so a
// typo must decline them rather than enable them.
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

// envDuration reads a Go duration ("720h", "30m"). An unparseable or
// non-positive value yields zero, which every caller reads as "off".
func envDuration(key string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key)))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// envDurationOr is envDuration for settings whose "off" is not zero. A start
// deadline of zero would reap every pod the instant it was created, so an
// unset or unparseable value must fall back to the default rather than to nil
// behaviour.
func envDurationOr(key string, def time.Duration) time.Duration {
	if d := envDuration(key); d > 0 {
		return d
	}
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		warn("ignoring an unparseable or non-positive duration; using the default",
			"variable", key, "value", raw, "default", def.String())
	}
	return def
}

// warn logs a configuration warning before the manager's logger is
// necessarily configured. A variable so a test can observe it.
var warn = func(msg string, keysAndValues ...any) { //nolint:gochecknoglobals // a variable so a test can observe it
	ctrl.Log.WithName("setup").Info(msg, keysAndValues...)
}

// envSeconds reads a plain integer seconds value (chart values express a
// staleness bound in seconds, not as a Go duration string). Zero or unset
// means "use the caller's own default".
func envSeconds(key string) time.Duration {
	if v := envInt(key, 0); v > 0 {
		return time.Duration(v) * time.Second
	}
	return 0
}

// maxActiveConversations resolves the cap on simultaneously ACTIVE
// conversations (one holding a runtime pod), reporting whether the deprecated
// MAX_RUNTIMES spelling supplied it. The rename is deliberate: the number is
// read by people who think in conversations, and `maxRuntimes` next to
// AgentRuntime CRs reads as a limit on runtime KINDS. MAX_RUNTIMES is honored
// for one release when the new name is unset.
func maxActiveConversations() (n int, deprecated bool) {
	if v, err := strconv.Atoi(os.Getenv("MAX_ACTIVE_CONVERSATIONS")); err == nil && v > 0 {
		return v, false
	}
	if v, err := strconv.Atoi(os.Getenv("MAX_RUNTIMES")); err == nil && v > 0 {
		return v, true
	}
	return 5, false
}

// maxActiveMembers resolves the cap on simultaneously ACTIVE Coordinator
// members — a conversation an `invoke` created, CausedBy set — independent
// of maxActiveConversations (separate-member-slot-pool design D-5). Unset or
// invalid falls back to 5, exactly like the conversations pool. MAX_RUNTIMES,
// the conversations pool's own deprecated alias, never feeds this pool.
func maxActiveMembers() int {
	if v, err := strconv.Atoi(os.Getenv("MAX_ACTIVE_MEMBERS")); err == nil && v > 0 {
		return v
	}
	return 5
}

// bootstrapContextClaim is the release-wide context claim, the bottom of the
// persistence chain.
//
// A one-line function so there is a name to pin a test to, and so the deleted
// dual-read has a headstone: HOME_PVC is NOT read. Its concept moved to another
// CR, and an alias resolving to a field that is not on that object would be
// worse than the failure it hides.
func bootstrapContextClaim() string { return os.Getenv("CONTEXT_PVC") }

// commandFromEnv parses RUNTIME_COMMAND_JSON (e.g. ["sh","-c","..."]) — used to
// run a stub worker during shadow verification.
func commandFromEnv() []string {
	raw := os.Getenv("RUNTIME_COMMAND_JSON")
	if raw == "" {
		return nil
	}
	var cmd []string
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		return nil
	}
	return cmd
}
