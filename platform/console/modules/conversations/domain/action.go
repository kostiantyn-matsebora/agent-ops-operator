// Package domain holds the conversations module's rules over plain data.
package domain

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"

// verbs maps each action the console may send to the manager's command verb.
// It is a closed set: anything else is refused before a call is made.
var verbs = map[string]string{ //nolint:gochecknoglobals // read-only closed inventory
	contract.ActionClose:        "close",
	contract.ActionReopen:       "reopen",
	contract.ActionDelete:       "delete",
	contract.ActionResetContext: "reset-context",
}

// Verb returns the manager's command verb for an action, or false when the
// action is not one the console sends.
func Verb(action string) (string, bool) {
	v, ok := verbs[action]
	return v, ok
}
