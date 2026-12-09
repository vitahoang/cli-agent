package keymap

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ParseReadline maps readline's `bind` notation to a chord: `\C-@` and
// `\C-space` are ctrl+space, `\e[Z` shift+tab, `\ea` and `\M-a` alt+a,
// `\e\C-m` alt+enter. A quoted sequence of keys ("\C-x\C-a") is keyed by its
// first chord, the one the terminal sees first and so the one it can take; every
// key in it must be one we understand. An unquoted sequence is an error.
func ParseReadline(s string) (Chord, error) {
	bad := func() (Chord, error) { return Chord{}, fmt.Errorf("unsupported key %q", s) }
	quoted := len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"'
	rest := s
	if quoted {
		rest = s[1 : len(s)-1]
	}
	first, rest, ok := readlineKey(rest)
	if !ok {
		return bad()
	}
	for quoted && rest != "" {
		if _, rest, ok = readlineKey(rest); !ok {
			return bad()
		}
	}
	if rest != "" {
		return bad()
	}
	return first, nil
}

// readlineKey reads one key press off the front of s.
func readlineKey(s string) (c Chord, rest string, ok bool) {
	switch {
	case strings.HasPrefix(s, `\M-`):
		// meta is escape in front: it applies to whatever key follows
		k, rest, ok := readlineKey(s[3:])
		k.Alt = true
		return k, rest, ok
	case strings.HasPrefix(s, `\C-`):
		return readlineCtrl(s[3:])
	case strings.HasPrefix(s, `\e`):
		return readlineEscape(s[2:])
	}
	return readlinePlain(s)
}

// readlineCtrl reads the key after `\C-`.
func readlineCtrl(s string) (Chord, string, bool) {
	if r, ok := strings.CutPrefix(s, "space"); ok {
		return Chord{Ctrl: true, Key: "space"}, r, true
	}
	if r, ok := strings.CutPrefix(s, `\\`); ok { // `\C-\\`: ctrl+backslash, spelled with its escape
		return Chord{Ctrl: true, Key: `\`}, r, true
	}
	if s == "" {
		return Chord{}, "", false
	}
	// parseOne knows the capitals (^M is enter, ^I tab); readline takes both cases
	k := s[0]
	switch k {
	case ' ':
		return Chord{Ctrl: true, Key: "space"}, s[1:], true
	case 'm', 'i':
		k -= 'a' - 'A'
	}
	c, ok := parseOne("^" + string(k))
	return c, s[1:], ok
}

// readlineEscape reads what follows `\e`: a terminal sequence, a lone escape,
// or the key that alt turns into.
func readlineEscape(s string) (Chord, string, bool) {
	switch {
	case s == "":
		return Chord{Key: "escape"}, "", true
	case s[0] == '[' || s[0] == 'O':
		if len(s) == 1 {
			return Chord{Alt: true, Key: string(s[0])}, "", true
		}
		// only the sequences zsh's parser knows: arrows and shift+tab
		if s[1] == 'Z' && s[0] == '[' {
			return Chord{Shift: true, Key: "tab"}, s[2:], true
		}
		if k, ok := csiKeys[s[1]]; ok {
			return Chord{Key: k}, s[2:], true
		}
		return Chord{}, "", false
	}
	k, rest, ok := readlineKey(s)
	k.Alt = true
	return k, rest, ok
}

// readlinePlain reads an unescaped character; `\\` and `\"` are the two
// escapes bind accepts for them.
func readlinePlain(s string) (Chord, string, bool) {
	if r, ok := strings.CutPrefix(s, `\\`); ok {
		return Chord{Key: `\`}, r, true
	}
	if r, ok := strings.CutPrefix(s, `\"`); ok {
		return Chord{Key: `"`}, r, true
	}
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 || r == utf8.RuneError || r == '\\' {
		return Chord{}, "", false
	}
	c, _ := parseOne(s[:size])
	return c, s[size:], true
}
