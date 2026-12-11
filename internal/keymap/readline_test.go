package keymap

import "testing"

func TestParseReadline(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`\C-x`, "ctrl+x"},
		{`\C-X`, "ctrl+x"},
		{`\C-@`, "ctrl+space"},
		{`\C-space`, "ctrl+space"},
		{`\C- `, "ctrl+space"},
		{`\C-m`, "enter"},
		{`\C-i`, "tab"},
		{`\C-j`, "ctrl+j"},
		{`\C-?`, "backspace"},
		{`\C-[`, "escape"},
		{`\C-\`, "ctrl+\\"},
		{`\M-x`, "alt+x"},
		{`\M-X`, "alt+shift+x"},
		{`\M-\C-x`, "ctrl+alt+x"},
		{`\ex`, "alt+x"},
		{`\eX`, "alt+shift+x"},
		{`\e\C-m`, "alt+enter"},
		{`\e[Z`, "shift+tab"},
		{`\e[A`, "up"},
		{`\e[B`, "down"},
		{`\e[C`, "right"},
		{`\e[D`, "left"},
		{`\eOA`, "up"},
		{`\e`, "escape"},
		{`a`, "a"},
		{`A`, "shift+a"},
		{` `, "space"},
		{`"\C-x"`, "ctrl+x"},
		{`"\e[Z"`, "shift+tab"},
		// a sequence of keys, quoted or not, is keyed by its first chord: that
		// is the key the terminal sees first, and so the one it can take
		{`"\C-x\C-a"`, "ctrl+x"},
		{`"\e[Z\C-a"`, "shift+tab"},
		// the bash plugin exports CLI_AGENT_KEYS without quotes
		{`\C-x\C-t`, "ctrl+x"},
		{`\C-x\C-a`, "ctrl+x"},
		{`\e[Z\C-a`, "shift+tab"},
	} {
		c, err := ParseReadline(tc.in)
		if err != nil || c.String() != tc.want {
			t.Errorf("ParseReadline(%q) = %q, %v; want %q", tc.in, c, err, tc.want)
		}
	}
	for _, bad := range []string{
		"",
		`\e[1;5C`,       // a CSI sequence we do not model (ctrl+right)
		`\M-`,           // a modifier with no key
		`\C-`,           // a modifier with no key
		`"\C-x\e[1;5C"`, // a quoted sequence with a key we do not model
	} {
		if c, err := ParseReadline(bad); err == nil {
			t.Errorf("ParseReadline(%q) = %v, want an error", bad, c)
		}
	}
}
