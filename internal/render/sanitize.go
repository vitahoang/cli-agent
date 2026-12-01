package render

import (
	"strings"
	"unicode/utf8"
)

// sanitizer strips terminal control sequences from model-originated text so
// it cannot move the cursor, set the clipboard (OSC 52), change the title,
// etc. It removes ESC-introduced sequences (CSI, OSC and other string
// sequences, two/three-byte escapes), C1 controls (U+0080-U+009F) and C0
// controls except \n, \t and \r. It keeps parser state, so a sequence split
// across two Text events is still removed, and buffers a UTF-8 rune split
// across events.
type sanitizer struct {
	st  int
	rem []byte // incomplete trailing UTF-8 bytes
}

const (
	stNormal   = iota
	stEsc      // after ESC
	stEscInter // ESC followed by intermediate bytes (0x20-0x2F)
	stCSI      // ESC [ ... until final byte 0x40-0x7E
	stStr      // OSC/DCS/SOS/PM/APC string until BEL or ST
	stStrEsc   // ESC seen inside a string (ESC \ ends it)
)

// clean sanitizes a self-contained string; an unterminated sequence is
// dropped and no state outlives the call.
func clean(s string) string {
	var z sanitizer
	return z.filter(s)
}

func (z *sanitizer) filter(s string) string {
	data := s
	if len(z.rem) > 0 {
		data = string(z.rem) + s
		z.rem = nil
	}
	var out strings.Builder
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRuneInString(data[i:])
		if r == utf8.RuneError && size == 1 {
			if !utf8.FullRuneInString(data[i:]) {
				z.rem = []byte(data[i:])
				break
			}
			i++ // invalid byte: drop
			continue
		}
		i += size
		z.step(r, &out)
	}
	return out.String()
}

func (z *sanitizer) step(r rune, out *strings.Builder) {
	switch z.st {
	case stNormal:
		switch {
		case r == 0x1b:
			z.st = stEsc
		case r == 0x9b: // C1 CSI
			z.st = stCSI
		case r == 0x90, r == 0x98, r == 0x9d, r == 0x9e, r == 0x9f: // C1 DCS SOS OSC PM APC
			z.st = stStr
		case r >= 0x80 && r <= 0x9f, r == 0x7f:
		case r < 0x20 && r != '\n' && r != '\t' && r != '\r':
		default:
			out.WriteRune(r)
		}
	case stEsc:
		switch {
		case r == '[':
			z.st = stCSI
		case r == ']', r == 'P', r == '_', r == '^', r == 'X':
			z.st = stStr
		case r >= 0x20 && r <= 0x2f:
			z.st = stEscInter
		case r == 0x1b:
		case r < 0x20: // not part of the sequence: reprocess
			z.st = stNormal
			z.step(r, out)
		default:
			z.st = stNormal // two-byte escape, consumed
		}
	case stEscInter:
		switch {
		case r >= 0x20 && r <= 0x2f:
		case r >= 0x30 && r <= 0x7e:
			z.st = stNormal
		default:
			z.st = stNormal
			z.step(r, out)
		}
	case stCSI:
		switch {
		case r >= 0x20 && r <= 0x3f:
		case r >= 0x40 && r <= 0x7e:
			z.st = stNormal
		default: // malformed: end the sequence and handle r normally
			z.st = stNormal
			z.step(r, out)
		}
	case stStr:
		switch r {
		case 0x07, 0x9c:
			z.st = stNormal
		case 0x1b:
			z.st = stStrEsc
		}
	case stStrEsc:
		if r == '\\' {
			z.st = stNormal
		} else {
			z.st = stEsc
			z.step(r, out)
		}
	}
}

// Sanitize strips terminal control sequences from s (see sanitizer). Use it
// for any text not authored by cli-agent itself, such as a child's stderr.
func Sanitize(s string) string { return clean(s) }
