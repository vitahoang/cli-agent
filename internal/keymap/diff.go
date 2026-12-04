package keymap

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// Conflict is one of our keys that another program or the system takes first.
type Conflict struct {
	Action string `json:"action"` // toggle, mode, backend, newline
	Chord  string `json:"chord"`
	Source string `json:"source"` // Ghostty, macOS
	Owner  string `json:"owner"`  // what it does there
	Hint   string `json:"hint"`
}

// Line is the one-line description doctor prints.
func (c Conflict) Line() string {
	return c.Action + " " + c.Chord + " is taken by " + c.Source + ": " + c.Owner
}

func hintFor(a Action, source string) string {
	where := source
	if source == "macOS" {
		where = "macOS (System Settings > Keyboard > Keyboard Shortcuts)"
	}
	if a.EnvVar == "" {
		return "unbind it in " + where
	}
	return "set " + a.EnvVar + " to another key, or unbind it in " + where
}

// Diff lists every binding in ext that has the same chord as one of ours, in
// a stable order, without duplicates.
func Diff(ours []Action, ext []Binding) []Conflict {
	var out []Conflict
	seen := map[string]bool{}
	for _, a := range ours {
		for _, b := range ext {
			if a.Chord != b.Chord {
				continue
			}
			c := Conflict{Action: a.Name, Chord: a.Chord.String(), Source: b.Source, Owner: b.Owner, Hint: hintFor(a, b.Source)}
			if k := identity(c); !seen[k] {
				seen[k] = true
				out = append(out, c)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return identity(out[i]) < identity(out[j]) })
	return out
}

func identity(c Conflict) string {
	return strings.Join([]string{c.Action, c.Chord, c.Source, c.Owner}, "|")
}

// Signature identifies a conflict set: "none" for an empty one, otherwise
// twelve hex digits of a hash over the sorted conflicts (not their hints).
func Signature(cs []Conflict) string {
	if len(cs) == 0 {
		return "none"
	}
	ids := make([]string, len(cs))
	for i, c := range cs {
		ids[i] = identity(c)
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:])[:12]
}
