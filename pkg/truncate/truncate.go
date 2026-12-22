// Package truncate shortens text for error messages, logs and prompts.
package truncate

// Tail returns the last n bytes of s, prefixed with "…" when s was cut, so
// the end of a long output (where errors usually are) is kept.
func Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
