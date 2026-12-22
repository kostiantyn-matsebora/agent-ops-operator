// Package log holds the log-line hygiene helper the adapters duplicated.
package log

import "strings"

// SanitizeText replaces CR and LF with "_" so a value derived from external
// content cannot forge a second log line. Chained strings.ReplaceAll is kept
// deliberately: it is the pattern gosecurity:S5145's analyzer recognizes as
// breaking the taint, which a strings.Map closure is not.
func SanitizeText(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", "_"), "\r", "_")
}
