package keymap

import (
	"errors"
	"sort"
	"strconv"
)

// Modifier bits in a symbolic hotkey's third parameter.
const (
	macShift   = 131072
	macControl = 262144
	macOption  = 524288
	macCommand = 1048576
)

// macNames are the documented ids worth naming; any other id is reported as
// "system shortcut N".
var macNames = map[int]string{
	7: "move focus to the menu bar", 8: "move focus to the Dock", 9: "move focus to the active or next window",
	10: "move focus to the window toolbar", 11: "move focus to the floating window",
	12: "turn Dock hiding on/off", 13: "move focus to status menus",
	27: "move focus to next window of the app", 32: "Mission Control", 33: "show application windows",
	60: "select previous input source", 61: "select next source in input menu",
	64: "show Spotlight search", 65: "show Finder search window",
	79: "move left a space", 81: "move right a space",
}

var macKeycodes = map[int]string{
	36: "enter", 48: "tab", 49: "space", 51: "backspace", 53: "escape",
	123: "left", 124: "right", 125: "down", 126: "up",
}

// ParseSymbolicHotkeys decodes the XML plist from
// `defaults export com.apple.symbolichotkeys -` into the enabled shortcuts.
// Parameters are [ascii, keycode, modifier mask]; disabled entries and ones
// that are not "standard" key shortcuts are left out.
func ParseSymbolicHotkeys(plist []byte) ([]Binding, error) {
	root, err := parsePlist(plist)
	if err != nil {
		return nil, err
	}
	top, _ := root.(map[string]any)
	hk, _ := top["AppleSymbolicHotKeys"].(map[string]any)
	if hk == nil {
		return nil, errors.New("no AppleSymbolicHotKeys in the plist")
	}
	ids := make([]string, 0, len(hk))
	for id := range hk {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var bs []Binding
	for _, id := range ids {
		e, _ := hk[id].(map[string]any)
		if on, _ := e["enabled"].(bool); !on {
			continue
		}
		val, _ := e["value"].(map[string]any)
		params, _ := val["parameters"].([]any)
		if len(params) != 3 {
			continue
		}
		ascii, ok1 := params[0].(int)
		code, ok2 := params[1].(int)
		mask, ok3 := params[2].(int)
		if !ok1 || !ok2 || !ok3 {
			continue
		}
		var c Chord
		c.Shift = mask&macShift != 0
		c.Ctrl = mask&macControl != 0
		c.Alt = mask&macOption != 0
		c.Super = mask&macCommand != 0
		switch k, named := macKeycodes[code]; {
		case named:
			c.Key = k
		case ascii > 32 && ascii < 127:
			c.Key = string(rune(ascii))
		default:
			continue
		}
		name := macNames[atoi(id)]
		if name == "" {
			name = "system shortcut " + id
		}
		bs = append(bs, Binding{Chord: c, Source: "macOS", Owner: name})
	}
	return bs, nil
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }
