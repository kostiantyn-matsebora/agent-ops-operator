package core

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// SDKVersion is the version of the frontend SDK this backend speaks. It leads
// the answer of GET /api/modules so the shell can refuse a module whose range
// excludes it.
const SDKVersion = "1.0.0"

// ErrorModuleDisabled is the error code a request to a route of a module that
// is not registered is answered with.
const ErrorModuleDisabled = "module_disabled"

const apiPrefix = "/api/"

var moduleIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Route is one HTTP route of a module. Pattern is a ServeMux pattern whose path
// MUST sit under /api/<id>/, which is what lets the core answer a disabled
// module with a named refusal. Permission is read or write; the core refuses
// the request with 403 naming it when the session lacks it.
type Route struct {
	Pattern    string
	Handler    http.Handler
	Permission string
}

// Entry is what a module's composition registers: its identity, the SDK range
// it supports, the permissions its routes use and its routes.
type Entry struct {
	ID          string
	Version     string
	SDK         string
	Permissions []string
	Routes      []Route
}

// ModuleInfo is one element of the GET /api/modules answer.
type ModuleInfo struct {
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	SDK         string   `json:"sdk"`
	Permissions []string `json:"permissions"`
}

// ModuleList is the GET /api/modules body.
type ModuleList struct {
	SDK     string       `json:"sdk"`
	Modules []ModuleInfo `json:"modules"`
}

// Registry holds the modules the backend composed. A module that is disabled is
// never registered: its routes do not exist and it is absent from the list.
type Registry struct {
	gate *Gate

	mu       sync.RWMutex
	entries  map[string]Entry
	disabled map[string]bool
}

// NewRegistry builds an empty registry whose routes are guarded by gate.
func NewRegistry(gate *Gate) *Registry {
	return &Registry{gate: gate, entries: map[string]Entry{}, disabled: map[string]bool{}}
}

// Register adds a module. It fails fast on anything that would break the
// prefix rule or shadow another module, instead of serving a half-mounted one.
func (r *Registry) Register(e Entry) error {
	if !moduleIDPattern.MatchString(e.ID) {
		return fmt.Errorf("module id %q must match %s", e.ID, moduleIDPattern)
	}
	prefix := apiPrefix + e.ID + "/"
	for _, route := range e.Routes {
		if err := checkRoute(prefix, route); err != nil {
			return fmt.Errorf("module %q: %w", e.ID, err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.entries[e.ID]; dup {
		return fmt.Errorf("module %q is registered twice", e.ID)
	}
	delete(r.disabled, e.ID)
	r.entries[e.ID] = e
	return nil
}

func checkRoute(prefix string, route Route) error {
	_, path, ok := strings.Cut(route.Pattern, " ")
	if !ok {
		path = route.Pattern
	}
	if !strings.HasPrefix(path, prefix) {
		return fmt.Errorf("route %q is outside %s", route.Pattern, prefix)
	}
	if route.Handler == nil {
		return fmt.Errorf("route %q has no handler", route.Pattern)
	}
	if route.Permission != PermissionRead && route.Permission != PermissionWrite {
		return fmt.Errorf("route %q has permission %q, want %q or %q", route.Pattern, route.Permission, PermissionRead, PermissionWrite)
	}
	return nil
}

// MarkDisabled records that a known module id is turned off, so its prefix
// answers module_disabled instead of falling through to the page fallback.
func (r *Registry) MarkDisabled(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, on := r.entries[id]; !on {
		r.disabled[id] = true
	}
}

// Has reports whether a module is registered.
func (r *Registry) Has(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.entries[id]
	return ok
}

// List answers GET /api/modules from the registered entries, ordered by id.
func (r *Registry) List() ModuleList {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := ModuleList{SDK: SDKVersion, Modules: make([]ModuleInfo, 0, len(r.entries))}
	for _, e := range r.entries {
		perms := append([]string{}, e.Permissions...)
		sort.Strings(perms)
		out.Modules = append(out.Modules, ModuleInfo{ID: e.ID, Version: e.Version, SDK: e.SDK, Permissions: perms})
	}
	sort.Slice(out.Modules, func(i, j int) bool { return out.Modules[i].ID < out.Modules[j].ID })
	return out
}

// Mount installs GET /api/modules, every registered module's routes behind the
// gate and the permission check, and a named refusal for every disabled
// module's prefix.
func (r *Registry) Mount(mux *http.ServeMux) {
	mux.Handle("GET /api/modules", r.gate.Read(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, r.List())
	})))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		for _, route := range e.Routes {
			mux.Handle(route.Pattern, r.guard(route))
		}
	}
	for id := range r.disabled {
		mux.Handle(apiPrefix+id+"/", disabledModule(id))
	}
}

// guard puts a route behind the gate and the permission its declaration names.
// A read is admitted by the gate alone. A write is refused 403 naming the
// permission when writes are off or no identity resolved, so a hidden button is
// never the only protection.
func (r *Registry) guard(route Route) http.Handler {
	return r.gate.Read(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if route.Permission == PermissionWrite && !r.gate.Allows(req, PermissionWrite) {
			WriteError(w, http.StatusForbidden, "permission "+PermissionWrite+" is required: writes are disabled or the request carries no identity")
			return
		}
		route.Handler.ServeHTTP(w, req)
	}))
}

func disabledModule(id string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusNotFound, map[string]string{fieldError: ErrorModuleDisabled, "module": id})
	})
}
