package keymap

import "strings"

// Binding is a key some other program or the system has taken: where it
// came from and what it does there.
type Binding struct {
	Chord  Chord
	Source string // "Ghostty" or "macOS"
	Owner  string // the action: a Ghostty action or a macOS shortcut name
}

var ghosttyMods = map[string]string{
	"ctrl": "ctrl", "control": "ctrl",
	"alt": "alt", "option": "alt", "opt": "alt",
	"shift": "shift",
	"super": "super", "cmd": "super", "command": "super", "meta": "super",
}

var ghosttyKeys = map[string]string{
	"return": "enter", "esc": "escape", "spacebar": "space",
	"arrow_up": "up", "arrow_down": "down", "arrow_left": "left", "arrow_right": "right",
	"backquote": "`", "equal": "=", "minus": "-", "plus": "+", "comma": ",", "period": ".",
	"slash": "/", "backslash": "\\", "semicolon": ";", "quote": "'",
	"bracket_left": "[", "bracket_right": "]",
}

// ParseGhostty reads `ghostty +list-keybinds` output. Bindings prefixed
// `unconsumed:` are skipped (Ghostty also passes the key through to the
// program); `performable:` is kept (the key is taken whenever the action can
// run), and `all:`/`global:` are plain bindings. A key sequence such as
// `ctrl+b>c` is keyed by its first chord, which Ghostty consumes.
func ParseGhostty(out string) []Binding {
	var bs []Binding
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimPrefix(line, "keybind"))
		line = strings.TrimSpace(strings.TrimPrefix(line, "="))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		skip := false
		for again := true; again; {
			again = false
			for _, p := range []string{"all:", "global:", "unconsumed:", "performable:"} {
				if rest, ok := strings.CutPrefix(line, p); ok {
					line, again = rest, true
					skip = skip || p == "unconsumed:"
				}
			}
		}
		if skip {
			continue
		}
		// The trigger ends at the first "=" that leaves a valid trigger:
		// "ctrl+==x" binds the key "=" and "ctrl++=x" the key "+".
		for i := 1; i < len(line); i++ {
			if line[i] != '=' {
				continue
			}
			if c, ok := parseGhosttyTrigger(line[:i]); ok {
				bs = append(bs, Binding{Chord: c, Source: "Ghostty", Owner: line[i+1:]})
				break
			}
		}
	}
	return bs
}

func parseGhosttyTrigger(s string) (Chord, bool) {
	if i := strings.Index(s, ">"); i > 0 && i < len(s)-1 {
		s = s[:i] // a sequence: its first chord is the one that is consumed
	}
	var mods, key string
	switch {
	case s == "+":
		key = "+"
	case strings.HasSuffix(s, "++"):
		mods, key = s[:len(s)-2], "+"
	case strings.HasSuffix(s, "+"):
		return Chord{}, false
	default:
		if i := strings.LastIndex(s, "+"); i >= 0 {
			mods, key = s[:i], s[i+1:]
		} else {
			key = s
		}
	}
	var c Chord
	if mods != "" {
		for _, m := range strings.Split(mods, "+") {
			switch ghosttyMods[strings.ToLower(m)] {
			case "ctrl":
				c.Ctrl = true
			case "alt":
				c.Alt = true
			case "shift":
				c.Shift = true
			case "super":
				c.Super = true
			default:
				return Chord{}, false
			}
		}
	}
	key = strings.TrimPrefix(key, "physical:")
	if key == "" {
		return Chord{}, false
	}
	if len(key) > 1 {
		key = strings.ToLower(key)
		if k, ok := ghosttyKeys[key]; ok {
			key = k
		}
	}
	c.Key = key
	return c, true
}
