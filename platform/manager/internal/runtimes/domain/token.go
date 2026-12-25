package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
)

// DeriveCoordinatorToken is the bearer token a conversation acting for a
// Coordinator presents to the manager's MCP verbs. It is derived, never stored:
// the manager validates a presented token by re-deriving it.
//
// The derivation is DUPLICATED on the coordination side (it authenticates the
// token this builds into a pod): the modules do not import one another, so a
// pin test in the composition's own tests holds the two equal.
func DeriveCoordinatorToken(masterKey, coordinatorName, conversationName string) string {
	mac := hmac.New(sha256.New, []byte(masterKey))
	mac.Write([]byte("coordinator:" + coordinatorName + ":" + conversationName))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
