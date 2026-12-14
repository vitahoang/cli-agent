package keymap

import (
	"os"
	"strings"
	"testing"
)

func TestParseZsh(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"^@", "ctrl+space"},
		{"^[[Z", "shift+tab"},
		{"^[a", "alt+a"},
		{"^[A", "alt+shift+a"},
		{"^[^M", "alt+enter"},
		{"^J", "ctrl+j"},
		{"^M", "enter"},
		{"^I", "tab"},
		{"^[", "escape"},
		{"^?", "backspace"},
		{"^[[A", "up"},
		{"^[OB", "down"},
		{`\e[Z`, "shift+tab"},
		{`\C-@`, "ctrl+space"},
		{`\M-a`, "alt+a"},
		{`^[ `, "alt+space"},
	} {
		c, err := ParseZsh(tc.in)
		if err != nil || c.String() != tc.want {
			t.Errorf("ParseZsh(%q) = %q, %v; want %q", tc.in, c, err, tc.want)
		}
	}
	for _, bad := range []string{"", "^[[1;5C", "ab"} {
		if c, err := ParseZsh(bad); err == nil {
			t.Errorf("ParseZsh(%q) = %v, want an error", bad, c)
		}
	}
}

func TestParseKeys(t *testing.T) {
	as, skipped := ParseKeys("zsh", "toggle=^@ mode=^[[Z backend=^[a newline=^[^M extra=^X")
	if len(skipped) != 0 || len(as) != 4 {
		t.Fatalf("%v %v", as, skipped)
	}
	if as[0].Name != "toggle" || as[0].Chord.String() != "ctrl+space" || as[0].EnvVar != "CLI_AGENT_KEY_TOGGLE" {
		t.Errorf("%+v", as[0])
	}
	if as[3].Name != "newline" || as[3].EnvVar != "" || as[3].Chord.String() != "alt+enter" {
		t.Errorf("%+v", as[3])
	}
	// empty means the defaults
	d, skipped := ParseKeys("zsh", "")
	if len(skipped) != 0 || len(d) != 4 || d[1].Chord.String() != "shift+tab" {
		t.Fatalf("%v %v", d, skipped)
	}
}

// One key we cannot read is skipped and named; the others still count. This
// holds for zsh too: it used to drop the whole list for the defaults.
func TestParseKeysSkipsWhatItCannotRead(t *testing.T) {
	for _, shell := range []string{"zsh", "bash"} {
		bad := map[string]string{"zsh": "^[[1;5C", "bash": `\e[1;5C`}[shell]
		good := map[string]string{"zsh": "^@", "bash": `\C-@`}[shell]
		as, skipped := ParseKeys(shell, "toggle="+good+" mode="+bad+" newline=^X^Y")
		if len(as) != 1 || as[0].Name != "toggle" {
			t.Errorf("%s: actions %+v", shell, as)
		}
		if len(skipped) != 2 || !strings.HasPrefix(skipped[0], "mode: ") || !strings.HasPrefix(skipped[1], "newline: ") {
			t.Errorf("%s: skipped %q", shell, skipped)
		}
	}
}

func TestParseKeysPerShellNotation(t *testing.T) {
	bash := `toggle=\C-@ mode=\e[Z backend=\ea newline=\e\C-m`
	as, skipped := ParseKeys("bash", bash)
	if len(skipped) != 0 || len(as) != 4 {
		t.Fatalf("%v %v", as, skipped)
	}
	for i, w := range []string{"ctrl+space", "shift+tab", "alt+a", "alt+enter"} {
		if as[i].Chord.String() != w {
			t.Errorf("%s = %s, want %s", as[i].Name, as[i].Chord, w)
		}
	}
	// the zsh spelling is not bash's: skipped, not guessed
	if as, skipped := ParseKeys("bash", "toggle=^@"); len(as) != 0 || len(skipped) != 1 {
		t.Errorf("%v %v", as, skipped)
	}
	// a multi-key sequence is exported without quotes: it is read, not skipped
	if as, skipped := ParseKeys("bash", `toggle=\C-x\C-t`); len(skipped) != 0 || len(as) != 1 || as[0].Chord.String() != "ctrl+x" {
		t.Errorf("%v %v", as, skipped)
	}
	// empty means that shell's defaults, in its own notation
	if as, skipped := ParseKeys("bash", ""); len(skipped) != 0 || len(as) != 4 || as[1].Chord.String() != "shift+tab" {
		t.Errorf("%v %v", as, skipped)
	}
	// an unknown or empty shell reads zsh notation
	for _, sh := range []string{"", "tcsh", "unknown"} {
		if as, skipped := ParseKeys(sh, "toggle=^@"); len(skipped) != 0 || len(as) != 1 || as[0].Chord.String() != "ctrl+space" {
			t.Errorf("%q: %v %v", sh, as, skipped)
		}
	}
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func has(bs []Binding, chord, owner string) bool {
	for _, b := range bs {
		if b.Chord.String() == chord && (owner == "" || b.Owner == owner) {
			return true
		}
	}
	return false
}

func TestParseGhosttyRealSample(t *testing.T) {
	bs := ParseGhostty(string(readTestdata(t, "ghostty_linux_list_keybinds.txt")))
	if len(bs) < 50 {
		t.Fatalf("only %d bindings parsed", len(bs))
	}
	for _, c := range []string{"ctrl+shift+tab", "ctrl+shift+c", "alt+f4"} {
		if !has(bs, c, "") {
			t.Errorf("%s missing", c)
		}
	}
	if !has(bs, "ctrl+=", "increase_font_size:1") || !has(bs, "ctrl++", "increase_font_size:1") {
		t.Error("= and + keys not split correctly")
	}
	if bs[0].Source != "Ghostty" {
		t.Errorf("source %q", bs[0].Source)
	}
}

func TestParseGhosttyPrefixes(t *testing.T) {
	bs := ParseGhostty(string(readTestdata(t, "ghostty_prefixes.txt")))
	if !has(bs, "ctrl+space", "toggle_quick_terminal") {
		t.Error("plain binding missing")
	}
	if has(bs, "shift+tab", "") {
		t.Error("unconsumed: binding must be skipped (the key passes through)")
	}
	if !has(bs, "alt+a", "copy_to_clipboard") {
		t.Error("performable: binding is kept (it consumes the key when it can run)")
	}
	if !has(bs, "ctrl+alt+enter", "toggle_visibility") || !has(bs, "alt+enter", "toggle_fullscreen") {
		t.Error("global:/all: prefix not stripped")
	}
	if !has(bs, "ctrl+b", "new_tab") {
		t.Error("a key sequence is keyed by its first chord")
	}
	if !has(bs, "super+`", "") {
		t.Errorf("backquote alias missing: %v", bs)
	}
}

func TestParseSymbolicHotkeysEnabled(t *testing.T) {
	bs, err := ParseSymbolicHotkeys(readTestdata(t, "macos_ctrl_space_enabled.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if !has(bs, "ctrl+space", "select previous input source") {
		t.Errorf("ctrl+space missing: %v", bs)
	}
	if !has(bs, "super+space", "") {
		t.Error("cmd+space missing")
	}
	if has(bs, "ctrl+alt+space", "") {
		t.Error("disabled entry 61 must be skipped")
	}
	if !has(bs, "ctrl+left", "") {
		t.Errorf("fn bit must be ignored: %v", bs)
	}
	if bs[0].Source != "macOS" {
		t.Errorf("source %q", bs[0].Source)
	}
}

func TestParseSymbolicHotkeysDisabled(t *testing.T) {
	bs, err := ParseSymbolicHotkeys(readTestdata(t, "macos_ctrl_space_disabled.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if has(bs, "ctrl+space", "") {
		t.Error("disabled ctrl+space reported")
	}
}

func TestParseSymbolicHotkeysGarbage(t *testing.T) {
	if _, err := ParseSymbolicHotkeys([]byte("not a plist")); err == nil {
		t.Error("garbage accepted")
	}
}

func ours(t *testing.T) []Action {
	t.Helper()
	as, skipped := ParseKeys("zsh", "")
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	return as
}

func TestDiffAndHints(t *testing.T) {
	mac, _ := ParseSymbolicHotkeys(readTestdata(t, "macos_ctrl_space_enabled.plist"))
	gh := ParseGhostty(string(readTestdata(t, "ghostty_prefixes.txt")))
	cs := Diff(ours(t), append(gh, mac...))
	got := map[string]bool{}
	for _, c := range cs {
		got[c.Action+"|"+c.Source+"|"+c.Chord] = true
	}
	for _, w := range []string{
		"toggle|Ghostty|ctrl+space", "toggle|macOS|ctrl+space",
		"backend|Ghostty|alt+a", "newline|Ghostty|alt+enter",
	} {
		if !got[w] {
			t.Errorf("missing conflict %s in %v", w, cs)
		}
	}
	if got["mode|Ghostty|shift+tab"] {
		t.Error("unconsumed binding reported")
	}
	for _, c := range cs {
		if c.Action == "toggle" && c.Source == "macOS" {
			if !strings.Contains(c.Hint, "CLI_AGENT_KEY_TOGGLE") || !strings.Contains(c.Hint, "unbind it in macOS") {
				t.Errorf("hint %q", c.Hint)
			}
			if !strings.Contains(c.Line(), "select previous input source") {
				t.Errorf("line %q", c.Line())
			}
		}
		if c.Action == "newline" && strings.Contains(c.Hint, "CLI_AGENT_KEY") {
			t.Errorf("newline has no override variable: %q", c.Hint)
		}
	}
}

func TestDiffNoConflictOnRealSample(t *testing.T) {
	bs := ParseGhostty(string(readTestdata(t, "ghostty_linux_list_keybinds.txt")))
	if cs := Diff(ours(t), bs); len(cs) != 0 {
		t.Errorf("unexpected: %v", cs)
	}
}

func TestSignature(t *testing.T) {
	if Signature(nil) != "none" {
		t.Errorf("empty set: %q", Signature(nil))
	}
	a := Conflict{Action: "toggle", Chord: "ctrl+space", Source: "macOS", Owner: "x"}
	b := Conflict{Action: "backend", Chord: "alt+a", Source: "Ghostty", Owner: "y"}
	s1, s2 := Signature([]Conflict{a, b}), Signature([]Conflict{b, a})
	if s1 != s2 || s1 == "none" || len(s1) != 12 {
		t.Errorf("%q %q", s1, s2)
	}
	if Signature([]Conflict{a}) == s1 {
		t.Error("different sets share a signature")
	}
	a.Hint = "other words" // the hint is not part of the identity
	if Signature([]Conflict{a, b}) != s1 {
		t.Error("hint changed the signature")
	}
}
