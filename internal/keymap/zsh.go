package keymap

import (
	"fmt"
	"strings"
)

var csiKeys = map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left"}

// ParseZsh maps zsh's bindkey notation to a chord: "^@" is ctrl+space,
// "^[[Z" shift+tab, "^[a" alt+a, "^[^M" alt+enter. It also reads \e, \C-x and
// \M-x. Sequences with more than one key press are an error.
func ParseZsh(s string) (Chord, error) {
	bad := func() (Chord, error) { return Chord{}, fmt.Errorf("unsupported key %q", s) }
	if s == "" {
		return bad()
	}
	// terminal sequences first: they start with the escape that means alt below
	for _, p := range []string{"^[[", "^[O", `\e[`, `\eO`} {
		if rest, ok := strings.CutPrefix(s, p); ok && len(rest) == 1 {
			if rest == "Z" && strings.HasSuffix(p, "[") {
				return Chord{Shift: true, Key: "tab"}, nil
			}
			if k, ok := csiKeys[rest[0]]; ok {
				return Chord{Key: k}, nil
			}
			return bad()
		}
	}
	var c Chord
	rest := s
	switch {
	case strings.HasPrefix(rest, "^["):
		c.Alt, rest = true, rest[2:]
	case strings.HasPrefix(rest, `\e`):
		c.Alt, rest = true, rest[2:]
	case strings.HasPrefix(rest, `\M-`):
		c.Alt, rest = true, rest[3:]
	}
	if rest == "" {
		if c.Alt && !strings.HasPrefix(s, `\M-`) {
			return Chord{Key: "escape"}, nil
		}
		return bad()
	}
	k, ok := parseOne(rest)
	if !ok {
		return bad()
	}
	k.Alt = c.Alt
	return k, nil
}

// parseOne reads exactly one key: "^X", "\C-x" or a single character.
func parseOne(s string) (Chord, bool) {
	if r, ok := strings.CutPrefix(s, `\C-`); ok {
		s = "^" + r
	}
	if strings.HasPrefix(s, "^") {
		if len(s) != 2 {
			return Chord{}, false
		}
		switch ch := s[1]; {
		case ch == '@':
			return Chord{Ctrl: true, Key: "space"}, true
		case ch == '?':
			return Chord{Key: "backspace"}, true
		case ch == '[':
			return Chord{Key: "escape"}, true
		case ch == 'M':
			return Chord{Key: "enter"}, true
		case ch == 'I':
			return Chord{Key: "tab"}, true
		case ch >= 'A' && ch <= 'Z':
			return Chord{Ctrl: true, Key: strings.ToLower(string(ch))}, true
		case ch >= 'a' && ch <= 'z', ch == '\\', ch == ']', ch == '^', ch == '_':
			return Chord{Ctrl: true, Key: string(ch)}, true
		}
		return Chord{}, false
	}
	r := []rune(s)
	if len(r) != 1 {
		return Chord{}, false
	}
	switch ch := r[0]; {
	case ch == ' ':
		return Chord{Key: "space"}, true
	case ch >= 'A' && ch <= 'Z':
		return Chord{Shift: true, Key: strings.ToLower(string(ch))}, true
	default:
		return Chord{Key: string(ch)}, true
	}
}
