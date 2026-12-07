package compute

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// An image may embed a URL, a local path or arbitrary bytes. Only display an
// ordinary last path component. Never pass the result to a filesystem lookup.
func recoveryBackingDisplayName(value string) string {
	if value == "" || !utf8.ValidString(value) || strings.ContainsAny(value, ":?#") ||
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return ""
	}
	name := path.Base(strings.ReplaceAll(value, "\\", "/"))
	if name == "." || name == ".." || name == "/" {
		return ""
	}
	return name
}
