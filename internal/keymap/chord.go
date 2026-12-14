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

// DefaultKeys is what the zsh plugin exports as CLI_AGENT_KEYS with no overrides.
const DefaultKeys = "toggle=^@ mode=^[[Z backend=^[a newline=^[^M"

// defaultReadlineKeys is the same four keys in readline notation.
const defaultReadlineKeys = `toggle=\C-@ mode=\e[Z backend=\ea newline=\e\C-m`

// notation is how one shell spells its keys: the parser for one chord and the
// keys the plugin exports with no overrides. Adding a shell is one line here.
type notation struct {
	parse    func(string) (Chord, error)
	defaults string
}

var notations = map[string]notation{
	"zsh":  {ParseZsh, DefaultKeys},
	"bash": {ParseReadline, defaultReadlineKeys},
}

// NormalizeShell is the name a shell's notation and cache go by: its own when
// we know it, zsh otherwise (an unset or unknown CLI_AGENT_SHELL, or a shell
// whose notation is not written yet).
func NormalizeShell(shell string) string {
	if _, ok := notations[shell]; ok {
		return shell
	}
	return "zsh"
}

// DefaultKeysFor is what that shell's plugin exports as CLI_AGENT_KEYS with no
// overrides.
func DefaultKeysFor(shell string) string {
	return notations[NormalizeShell(shell)].defaults
}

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

// ParseKeys reads the plugin's CLI_AGENT_KEYS ("toggle=^@ mode=... ") in the
// shell's notation into actions, in a fixed order. Unknown names are ignored,
// absent ones are left out; an empty string means the shell's defaults. A key
// that cannot be parsed is skipped, not fatal, and named in skipped
// ("mode: unsupported key ...") so the caller can say so.
func ParseKeys(shell, s string) (actions []Action, skipped []string) {
	n := notations[NormalizeShell(shell)]
	if strings.TrimSpace(s) == "" {
		s = n.defaults
	}
	m := map[string]string{}
	for _, f := range strings.Fields(s) {
		if k, v, ok := strings.Cut(f, "="); ok {
			m[k] = v
		}
	}
	for _, av := range actionVars {
		v, ok := m[av.name]
		if !ok {
			continue
		}
		c, err := n.parse(v)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", av.name, err))
			continue
		}
		actions = append(actions, Action{Name: av.name, EnvVar: av.env, Chord: c})
	}
	return actions, skipped
}
