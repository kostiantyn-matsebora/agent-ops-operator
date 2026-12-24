package httptransport

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// bearerPrefix is the Authorization scheme every manager-facing contract uses.
const bearerPrefix = "Bearer "

// BearerToken reads the token from a request's Authorization header, empty when
// the header is absent or carries another scheme. It decides nothing about the
// token's validity — that is ValidBearer's job.
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, bearerPrefix) {
		return ""
	}
	return strings.TrimPrefix(h, bearerPrefix)
}

// ValidBearer reports whether the request carries exactly want as its bearer
// token, compared in constant time so a refusal leaks nothing about the token
// through its timing. An empty want never matches: a surface with no configured
// credential admits nobody.
func ValidBearer(r *http.Request, want string) bool {
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(BearerToken(r)), []byte(want)) == 1
}
