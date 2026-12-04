// Package keymap finds keys that cli-agent binds but the terminal or the
// operating system takes first. Parsing and diffing are pure functions of text
// (the zsh key notation, `ghostty +list-keybinds`, the macOS symbolic hotkeys
// plist); scan.go holds the thin wrappers that run the commands.
package keymap

import (
	"fmt"
	"strings"
)

// Chord is one normalized key press: modifiers plus a lowercase key name
// ("space", "tab", "enter", "a", "left", ...).
type Chord struct {
	Ctrl, Alt, Shift, Super bool
	Key                     string
}

// String is the canonical form, modifiers in a fixed order: "ctrl+alt+shift+super+key".
func (c Chord) String() string {
	var p []string
	if c.Ctrl {
		p = append(p, "ctrl")
	}
	if c.Alt {
		p = append(p, "alt")
	}
	if c.Shift {
		p = append(p, "shift")
	}
	if c.Super {
		p = append(p, "super")
	}
	return strings.Join(append(p, c.Key), "+")
}

// DefaultKeys is what the plugin exports as CLI_AGENT_KEYS with no overrides.
const DefaultKeys = "toggle=^@ mode=^[[Z backend=^[a newline=^[^M"

// Action is one cli-agent key: its name, the variable that overrides it (""
// when there is none) and its effective chord.
type Action struct {
	Name, EnvVar string
	Chord        Chord
}

var actionVars = []struct{ name, env string }{
	{"toggle", "CLI_AGENT_KEY_TOGGLE"},
	{"mode", "CLI_AGENT_KEY_MODE"},
	{"backend", "CLI_AGENT_KEY_BACKEND"},
	{"newline", ""},
}

// ParseKeys reads the plugin's CLI_AGENT_KEYS ("toggle=^@ mode=... ") into
// actions, in a fixed order. Unknown names are ignored, absent ones are left
// out; an empty string means DefaultKeys. A chord that cannot be parsed is an
// error.
func ParseKeys(s string) ([]Action, error) {
	if strings.TrimSpace(s) == "" {
		s = DefaultKeys
	}
	m := map[string]string{}
	for _, f := range strings.Fields(s) {
		if k, v, ok := strings.Cut(f, "="); ok {
			m[k] = v
		}
	}
	var out []Action
	for _, av := range actionVars {
		v, ok := m[av.name]
		if !ok {
			continue
		}
		c, err := ParseZsh(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", av.name, err)
		}
		out = append(out, Action{Name: av.name, EnvVar: av.env, Chord: c})
	}
	return out, nil
}
