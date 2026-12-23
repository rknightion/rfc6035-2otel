// Package sendername defines the identity of configured sender labels.
package sendername

import "strings"

// Unknown is the label reserved for an unconfigured source.
const Unknown = "unknown"

// Key gives the case-insensitive identity of name without changing its display spelling.
func Key(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
