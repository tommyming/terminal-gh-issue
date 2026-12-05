package gh

import (
	"strings"
	"unicode/utf8"
)

// Sanitize makes third-party text safe to send to a terminal. Issue and
// comment text arrives as untrusted input, and a raw ESC byte in it would let
// its author run escape sequences (clipboard writes, fake status reports,
// screen resets) through this app. It drops whole escape sequences and the
// other C0 and C1 control characters, keeping newlines and tabs, and turns
// invalid UTF-8 into U+FFFD.
func Sanitize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == 0x1b:
			i += size + sequenceLen(s[i+size:])
			continue
		case r == utf8.RuneError && size == 1:
			b.WriteRune(utf8.RuneError)
		case r == '\n' || r == '\t',
			!(r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)):
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// sequenceLen returns how many bytes follow ESC in the escape sequence that
// starts with s, or all of s when the sequence is unterminated.
func sequenceLen(s string) int {
	if s == "" {
		return 0
	}
	switch s[0] {
	case '[': // CSI: parameter and intermediate bytes, then a final byte
		for i := 1; i < len(s); i++ {
			if s[i] == 0x1b {
				return i
			}
			if c := s[i]; c >= 0x40 && c <= 0x7e {
				return i + 1
			}
		}
		return len(s) // unterminated: drop the rest of the sequence
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: ended by BEL or ESC \
		for i := 1; i < len(s); i++ {
			switch s[i] {
			case 0x07:
				return i + 1
			case 0x1b: // ESC \ ends it; any other ESC cancels it, as in xterm
				if i+1 < len(s) && s[i+1] == '\\' {
					return i + 2
				}
				return i
			}
		}
		return len(s) // unterminated: the rest is part of the sequence
	case '(', ')', '#', '%', '*', '+', '-', '.', '/': // charset and line-size selections
		return min(2, len(s))
	}
	return min(1, len(s))
}
