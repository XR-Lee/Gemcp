package validation

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Error carries a client-safe validation message for one package domain.
type Error[Domain any] struct {
	Message string
}

func (e *Error[Domain]) Error() string { return e.Message }

// BoundedMessage joins whitespace-separated words with single spaces and appends
// "..." when the result exceeds maxRunes. Keep the original bytes for short
// messages, including invalid UTF-8, as strings.Fields does.
func BoundedMessage(value string, maxRunes int) string {
	if len(value) <= maxRunes {
		return strings.Join(strings.Fields(value), " ")
	}

	var out strings.Builder
	out.Grow(maxRunes + len("..."))
	remaining := maxRunes
	space := false
	for _, r := range value {
		if unicode.IsSpace(r) {
			space = out.Len() > 0
			continue
		}
		if space && remaining > 0 {
			out.WriteByte(' ')
			remaining--
		}
		if remaining == 0 {
			out.WriteString("...")
			return out.String()
		}
		out.WriteRune(r)
		remaining--
		space = false
	}
	// WriteRune replaces invalid bytes. Only truncated messages historically
	// underwent that conversion.
	if !utf8.ValidString(value) {
		return strings.Join(strings.Fields(value), " ")
	}
	return out.String()
}
