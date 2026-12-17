package fk2

import (
	"strings"
	"unicode/utf8"
)

// Encode percent-encodes the three octets '%', '_' and ':' (spec 7), uppercase
// hex, in a single pass. Every other octet passes through unchanged.
func Encode(s string) string {
	if !strings.ContainsAny(s, "%_:") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '%':
			b.WriteString("%25")
		case '_':
			b.WriteString("%5F")
		case ':':
			b.WriteString("%3A")
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// RenderedTagName is enc(name) "_" enc(instance) "_" enc(prefix) (spec 4.4).
func RenderedTagName(name, instance, prefix string) string {
	return Encode(name) + "_" + Encode(instance) + "_" + Encode(prefix)
}

// checkText rejects free text that is not well-formed UTF-8 (spec 2).
func checkText(ss ...string) error {
	for _, s := range ss {
		if !utf8.ValidString(s) {
			return newErr(CodeInvalidInput, "text is not valid UTF-8")
		}
	}
	return nil
}
