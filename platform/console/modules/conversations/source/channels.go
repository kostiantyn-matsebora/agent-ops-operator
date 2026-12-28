package source

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

// credentialReaderSalt is the projected Channel key that salts a reader's key.
const credentialReaderSalt = "readerSalt"

// Channels reads the console channel the settings resolved.
type Channels struct{ settings *core.Settings }

// NewChannels wraps the core settings.
func NewChannels(s *core.Settings) *Channels { return &Channels{settings: s} }

// Primary is the console Channel conversations bind to, "" while none resolved.
func (c *Channels) Primary() string { return c.settings.PrimaryChannel() }

// Names lists every served channel, sorted.
func (c *Channels) Names() []string { return c.settings.ChannelNames() }

// WritesAllowed is the effective write gate.
func (c *Channels) WritesAllowed() bool { return c.settings.WritesAllowed() }

// ReaderKey turns a resolved identity into the opaque key sent upstream.
//
// Salted, because addresses are low-entropy: a bare sha256 of a known address is
// confirmable by anyone holding the CR and a list of colleagues, which is
// exactly the disclosure hashing exists to prevent. With no salt projected this
// returns "" and every read falls back to the channel-wide mark: degraded, not
// silently unsalted. An empty identity also returns "": under static-token auth
// everyone resolves to "token" and holders share one key.
func (c *Channels) ReaderKey(identity string) string {
	return readerKey(core.ProjectedCredential(credentialReaderSalt), identity)
}

func readerKey(salt, identity string) string {
	if identity == "" || salt == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(salt + "\x00" + identity))
	return "sha256:" + hex.EncodeToString(sum[:])
}
