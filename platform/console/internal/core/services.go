package core

import (
	"errors"
	"net/http"
)

// Services is what the BFF core hands a module's composition entry: the shared
// sources and the places a module registers itself. A module reads upstream
// systems only through these, from its own `source` layer.
type Services struct {
	Config   *Config
	Settings *Settings
	// Cache is the ONE cache of every watched kind, the agentops.dev kinds and
	// the install kinds over the Kubernetes source, conversations and signals
	// over the manager's state surface.
	Cache *Cache
	// Activity is the ONE upstream activity connection, however many modules
	// and browsers read it.
	Activity *ActivityWindow
	// Trace is the ONE upstream run-trace connection (GET
	// /channel/trace/stream), fanned out to every browser's /api/stream
	// connection and otherwise holding nothing (design D1/D3).
	Trace *TraceFeed
	// Manager is the client authenticated as the channel identity.
	Manager  *Manager
	Gate     *Gate
	Registry *Registry
	Stream   *Stream

	server *Server
}

// activityWindowSize is how many manager events the one activity feed keeps.
const activityWindowSize = 5000

// NewServices opens the core over src: the manager client, the one activity feed
// and the one cache of every watched kind, with the gate, registry and live
// stream. It starts nothing; Run does.
func NewServices(cfg *Config, src Source) *Services {
	mgr := NewManager(cfg.ManagerURL, cfg.AdapterToken)
	activity := NewActivityWindow(mgr, activityWindowSize)
	trace := NewTraceFeed(mgr, cfg.AdapterName)
	cache := NewCache(src, append(append([]string{}, ConfigurableKinds...), InstallKinds...))
	server := NewServer(cfg, activity.Cursor)
	server.Icons = IconProxy(mgr)
	// One upstream activity connection however many modules and browsers listen.
	server.Stream.Add(SubscribedFeed("activity", activity.Subscribe, nil))
	// One upstream trace connection, relayed to every browser untouched — no
	// per-viewer filtering here, the manager already scoped it (design D5) and
	// a browser filters to the one conversation it is displaying.
	server.Stream.Add(SubscribedFeed("trace", trace.Subscribe, nil))
	return &Services{
		Config: cfg, Settings: server.Settings, Cache: cache, Activity: activity, Trace: trace, Manager: mgr,
		Gate: server.Gate, Registry: server.Registry, Stream: server.Stream, server: server,
	}
}

// Handler is the core's routes plus every registered module's.
func (s *Services) Handler() http.Handler { return s.server.Handler() }

// ErrModuleAbsent is returned, wrapped with the module's id, by a call into a
// module that is not composed (disabled, or never built into this binary). A
// module that depends on another receives that dependency as its contract
// interface and may receive none; it refuses the call with this error instead of
// dereferencing nil, and degrades its own answer.
var ErrModuleAbsent = errors.New("module is not composed")

// AbsentError names the module a refused call was addressed to.
type AbsentError struct{ Module string }

func (e *AbsentError) Error() string { return "module " + e.Module + " is not composed" }

// Is makes errors.Is(err, ErrModuleAbsent) true for every AbsentError.
func (e *AbsentError) Is(target error) bool { return target == ErrModuleAbsent }

// Absent returns the refusal for a call into module id.
func Absent(id string) error { return &AbsentError{Module: id} }
