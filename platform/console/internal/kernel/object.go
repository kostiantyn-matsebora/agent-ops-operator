// Package kernel is the plain data every console component shares and none
// owns: the object the read-only source returns, the resource names, the
// console's read of each agentops.dev spec, the health a kind's conditions give
// and the shapes the manager reports. It holds no HTTP, no Kubernetes client and
// no rule of any one module, so a domain package may import it.
package kernel

import "encoding/json"

// Object is one custom resource, kept as parsed metadata plus the untouched
// spec/status. The console interprets as little as it can get away with:
// opaque `config` blocks pass through to the browser verbatim, exactly as the
// manager treats them.
type Object struct {
	Kind     string          `json:"kind"` // resource plural
	Metadata Metadata        `json:"metadata"`
	Spec     json.RawMessage `json:"spec,omitempty"`
	Status   json.RawMessage `json:"status,omitempty"`
}

// Metadata is the object metadata the console displays or keys on.
type Metadata struct {
	Name              string `json:"name"`
	Namespace         string `json:"namespace,omitempty"`
	UID               string `json:"uid,omitempty"`
	ResourceVersion   string `json:"resourceVersion,omitempty"`
	CreationTimestamp string `json:"creationTimestamp,omitempty"`
	// DeletionTimestamp is set once an object is being deleted and a finalizer
	// still holds it. For a Conversation that is the close-topics finalizer
	// draining, which can hold the object for up to two minutes — long enough
	// for a closed conversation to keep reading as an open one.
	DeletionTimestamp string            `json:"deletionTimestamp,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
}

// Condition is the standard metav1.Condition shape, read generically from
// status.conditions so every kind drills down the same way.
type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

// Conditions parses status.conditions. A kind that reports none yields nil —
// "no conditions" is a real answer, never an error.
func (o *Object) Conditions() []Condition {
	if len(o.Status) == 0 {
		return nil
	}
	var st struct {
		Conditions []Condition `json:"conditions"`
	}
	if err := json.Unmarshal(o.Status, &st); err != nil {
		return nil
	}
	return st.Conditions
}

// Condition returns one condition by type, or nil.
func (o *Object) Condition(condType string) *Condition {
	for _, c := range o.Conditions() {
		if c.Type == condType {
			cp := c
			return &cp
		}
	}
	return nil
}
