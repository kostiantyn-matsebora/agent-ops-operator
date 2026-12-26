package domain

import (
	"regexp"
	"strings"
)

// FilterRequirement is the matchExpressions-shaped test a caller asks this
// package to evaluate — field-for-field what
// agentopsv1alpha1.AttributeFilterRequirement carries, kept as its own type
// so the domain stays free of the API types (the trigger edge maps one to the
// other).
type FilterRequirement struct {
	Key      string
	Operator string
	Values   []string
}

// The operators of a matchExpressions requirement, the closed set a
// Kubernetes label selector knows.
const (
	opIn           = "In"
	opNotIn        = "NotIn"
	opExists       = "Exists"
	opDoesNotExist = "DoesNotExist"
)

// Label syntax, the rules a Kubernetes label selector applies to a key and to
// a value. They are restated here, not imported, because the domain may not
// name k8s.io; the semantics are the selector's own, and a requirement that
// breaks them fails CLOSED (Admits).
const (
	maxLabelValueLen   = 63
	maxLabelNameLen    = 63
	maxLabelPrefixLen  = 253
	labelNamePattern   = `^([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9]$`
	labelValuePattern  = `^(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])?$`
	dnsSubdomainFormat = `^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
)

var (
	labelNameRE   = regexp.MustCompile(labelNamePattern)
	labelValueRE  = regexp.MustCompile(labelValuePattern)
	dnsSubdomainR = regexp.MustCompile(dnsSubdomainFormat)
)

// compiled is one requirement that passed validation.
type compiled struct {
	key    string
	op     string
	values map[string]struct{}
}

// Filter is requirements compiled once, ready to test many signals without
// re-validating the same list per signal. A batch ingest call has one
// requirement list and many signals — compiling once and reusing keeps
// evaluating a whole batch linear in the number of signals.
type Filter struct {
	reqs []compiled
	// malformed is set when a requirement could not be built (see Admits's
	// own fail-closed contract) — captured here rather than returned from
	// Compile so a caller gets one thing to hold per filter, not a
	// (*Filter, error) pair to thread through a loop.
	malformed bool
}

// Compile builds requirements into a Filter once. An empty list compiles to a
// Filter that admits everything, matching Admits's own empty-list case.
func Compile(requirements []FilterRequirement) *Filter {
	f := &Filter{reqs: make([]compiled, 0, len(requirements))}
	for _, r := range requirements {
		c, ok := compileOne(r)
		if !ok {
			return &Filter{malformed: true}
		}
		f.reqs = append(f.reqs, c)
	}
	return f
}

// compileOne validates one requirement the way a label selector does: a
// qualified-name key, label-value values, and an arity the operator allows.
func compileOne(r FilterRequirement) (compiled, bool) {
	if !validLabelKey(r.Key) {
		return compiled{}, false
	}
	switch r.Operator {
	case opIn, opNotIn:
		if len(r.Values) == 0 {
			return compiled{}, false
		}
	case opExists, opDoesNotExist:
		if len(r.Values) != 0 {
			return compiled{}, false
		}
	default:
		return compiled{}, false
	}
	set := make(map[string]struct{}, len(r.Values))
	for _, v := range r.Values {
		if !validLabelValue(v) {
			return compiled{}, false
		}
		set[v] = struct{}{}
	}
	return compiled{key: r.Key, op: r.Operator, values: set}, true
}

func validLabelKey(key string) bool {
	prefix, name, hasPrefix := strings.Cut(key, "/")
	if !hasPrefix {
		name = key
	} else if prefix == "" || len(prefix) > maxLabelPrefixLen || !dnsSubdomainR.MatchString(prefix) {
		return false
	}
	return name != "" && len(name) <= maxLabelNameLen && !strings.Contains(name, "/") && labelNameRE.MatchString(name)
}

func validLabelValue(v string) bool {
	return len(v) <= maxLabelValueLen && labelValueRE.MatchString(v)
}

// Admits reports whether attrs satisfies every requirement this Filter was
// compiled from — the same semantics a Kubernetes label selector applies.
//
// A requirement that failed to validate at Compile time (e.g. In/NotIn with
// no values, or Exists/DoesNotExist with some) FAILS CLOSED here: the whole
// selector is treated as never-satisfied rather than skipping just that one
// requirement, so a malformed filter can only narrow admission, never widen
// it (design: "A malformed value/operator combination fails closed").
func (f *Filter) Admits(attrs map[string]string) bool {
	if f.malformed {
		return false
	}
	for i := range f.reqs {
		if !f.reqs[i].matches(attrs) {
			return false
		}
	}
	return true
}

func (c *compiled) matches(attrs map[string]string) bool {
	value, present := attrs[c.key]
	switch c.op {
	case opIn:
		_, in := c.values[value]
		return present && in
	case opNotIn:
		_, in := c.values[value]
		return !present || !in
	case opExists:
		return present
	default:
		return !present
	}
}

// Admits is the single-shot convenience form of Compile(requirements).Admits
// (attrs) — same fail-closed contract, same empty-list "admits everything"
// case. Prefer Compile directly when testing many signals against one
// requirement list, since this re-compiles on every call.
func Admits(requirements []FilterRequirement, attrs map[string]string) bool {
	return Compile(requirements).Admits(attrs)
}
