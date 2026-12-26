package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// credentialEnvPrefix is what the adapter contract advertises for a channel's
// projected credentials: AGENTOPS_CRED_<CHANNEL>_<key>.
const credentialEnvPrefix = "AGENTOPS_CRED_" //nolint:gosec // an environment variable prefix, not a credential

// Projected credential keys the console reads out of its own environment.
const (
	CredentialUIToken      = "uiToken"
	CredentialCommandToken = "commandToken"
)

// ProjectedCredential returns the value of the credential key (for example
// `commandToken`) the kubelet projected into this pod for the console Channel,
// or "" when none has arrived.
//
// The variable is AGENTOPS_CRED_<CHANNEL>_<key>. The prefix is derived from the
// channel's name, which the pod learns only after it starts, but its SHAPE is
// fixed by the adapter contract, so it is recognised rather than waited for.
// Matching is by suffix and the names are walked in sorted order, so the answer
// is the same on every call. It is read fresh each time: a Secret key added to
// a running install appears in the next pod, never in this one, and the
// callers still must not cache an absent value.
func ProjectedCredential(key string) string {
	suffix := "_" + key
	var names []string
	for _, kv := range os.Environ() {
		name, value, ok := strings.Cut(kv, "=")
		if ok && value != "" && strings.HasPrefix(name, credentialEnvPrefix) && strings.HasSuffix(name, suffix) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return os.Getenv(names[0])
}

// ChannelConfig is the console's reading of the served Channel's spec.config.
// Everything is optional: a console channel needs no configuration to work.
//
// It is the only place the console's own settings can arrive, since a
// ChannelAdapter CR is pure implementation and carries no configuration or env.
type ChannelConfig struct {
	// DisplayName labels the surface in the UI.
	DisplayName string `json:"displayName,omitempty"`
	// WriteEnabled gates every write. A POINTER so "unset" is distinguishable
	// from "false": unset takes the process default, and only an explicit false
	// makes the console a strict viewer.
	WriteEnabled *bool `json:"writeEnabled,omitempty"`
	// AuthEnabled says whether the console authenticates browsers. A POINTER
	// for the same reason, with a sharper edge: unset must take the process
	// default (on), because a config that lost the field would otherwise
	// disable the only gate.
	AuthEnabled           *bool  `json:"authEnabled,omitempty"`
	ExternalAuthenticator string `json:"externalAuthenticator,omitempty"`
	// SignalSource names the SignalSource this console originates from.
	SignalSource string `json:"signalSource,omitempty"`
	// MetricsURL is an optional Prometheus/VictoriaMetrics query endpoint.
	MetricsURL string `json:"metricsUrl,omitempty"`
	// DefaultLook and DefaultTheme name what a viewer gets when they chose none.
	// Unvalidated here: the shell passes only a registered one on.
	DefaultLook  string `json:"defaultLook,omitempty"`
	DefaultTheme string `json:"defaultTheme,omitempty"`
	// Modules is console.modules.<id>.enabled, keyed by module id. A module
	// absent from the map is enabled: only an explicit false disables it.
	Modules map[string]ModuleSetting `json:"modules,omitempty"`
}

// ModuleSetting is one module's entry of ChannelConfig.Modules.
type ModuleSetting struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// Settings resolves every console setting the same way: the served Channel's
// config first, the process default second. The Channel list arrives from the
// manager AFTER the process is up, so a value read once at startup would always
// be the default for a chart-configured install.
type Settings struct {
	defaults *Config

	mu       sync.RWMutex
	channel  ChannelConfig
	channels []string
}

// NewSettings builds the resolver over the process defaults.
func NewSettings(defaults *Config) *Settings {
	return &Settings{defaults: defaults}
}

// Adopt records the served Channel's config. It replaces the previous one
// whole, so a field the chart removes stops applying.
func (s *Settings) Adopt(cfg ChannelConfig) {
	s.mu.Lock()
	s.channel = cfg
	s.mu.Unlock()
}

// AdoptChannels records the names of the Channels this adapter serves, sorted.
// It replaces the previous list whole.
func (s *Settings) AdoptChannels(names []string) {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	s.mu.Lock()
	s.channels = sorted
	s.mu.Unlock()
}

// ChannelNames lists the served Channels, sorted.
func (s *Settings) ChannelNames() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.channels...)
}

// PrimaryChannel is the console Channel conversations bind to: with several
// served, the first by name, which only decides which one the UI treats as "the
// console channel". Empty while none has resolved.
func (s *Settings) PrimaryChannel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.channels) == 0 {
		return ""
	}
	return s.channels[0]
}

// Channel returns the adopted Channel config.
func (s *Settings) Channel() ChannelConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.channel
}

// Token returns the valid browser token: the projected `uiToken` credential,
// else the env fallback. Empty means the console is UNCONFIGURED and every
// authenticated route stays closed — an unset token must never read as "no
// authentication required".
func (s *Settings) Token() string {
	if t := ProjectedCredential(CredentialUIToken); t != "" {
		return t
	}
	return s.defaults.UIToken
}

// WritesAllowed is the effective write gate. Only an EXPLICIT false in the
// Channel's config disables: an absent field is not a decision.
func (s *Settings) WritesAllowed() bool {
	if v := s.Channel().WriteEnabled; v != nil {
		return *v
	}
	return s.defaults.WriteEnabled
}

// MetricsURL is the optional metrics backend's query endpoint: the served
// Channel's config first, the process default second. Empty means none.
func (s *Settings) MetricsURL() string {
	if v := strings.TrimSpace(s.Channel().MetricsURL); v != "" {
		return v
	}
	return strings.TrimSpace(s.defaults.MetricsURL)
}

// ExternalAuthenticatorName is the release's declaration of what authenticates
// browsers when the console does not.
func (s *Settings) ExternalAuthenticatorName() string {
	if v := strings.TrimSpace(s.Channel().ExternalAuthenticator); v != "" {
		return v
	}
	return strings.TrimSpace(s.defaults.ExternalAuthenticator)
}

// AuthIsExternal reports that the release DECLARED authentication to happen in
// front of the console. It takes TWO deliberate statements — authentication
// turned off AND a named authenticator — because either alone is a half-applied
// configuration, and the console stays closed on it: no absent value opens a
// door.
func (s *Settings) AuthIsExternal() bool {
	enabled := s.defaults.AuthEnabled
	if v := s.Channel().AuthEnabled; v != nil {
		enabled = *v
	}
	return !enabled && s.ExternalAuthenticatorName() != ""
}

// ModuleEnabled reports whether console.modules.<id>.enabled lets the module
// run. A module the config does not mention is enabled.
func (s *Settings) ModuleEnabled(id string) bool {
	if m, ok := s.Channel().Modules[id]; ok && m.Enabled != nil {
		return *m.Enabled
	}
	return true
}

// ParseChannelConfig reads a Channel's opaque spec.config. An empty config is
// valid and yields the zero value.
func ParseChannelConfig(raw json.RawMessage) (ChannelConfig, error) {
	var cfg ChannelConfig
	if len(raw) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ChannelConfig{}, fmt.Errorf("spec.config is not valid JSON for the console adapter: %w", err)
	}
	return cfg, nil
}

// LoadChannelConfig reads the config of the first Channel the manager says this
// adapter serves, so the backend can decide which modules to compose before it
// serves anything. found is false when the adapter serves no Channel yet.
func LoadChannelConfig(ctx context.Context, mgr *Manager, adapter string) (cfg ChannelConfig, found bool, err error) {
	infos, err := mgr.Channels(ctx, adapter)
	if err != nil {
		return ChannelConfig{}, false, fmt.Errorf("list channels served by %q: %w", adapter, err)
	}
	if len(infos) == 0 {
		return ChannelConfig{}, false, nil
	}
	cfg, err = ParseChannelConfig(infos[0].Config)
	if err != nil {
		return ChannelConfig{}, false, fmt.Errorf("channel %q: %w", infos[0].Name, err)
	}
	return cfg, true, nil
}
