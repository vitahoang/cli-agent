package envtab

import (
	"bytes"
	"slices"
	"strings"
)

// current.sh only exports: it cannot remove a variable that the backend
// process inherited from whichever tab started it (AWS_PROFILE=prod) and the
// asking tab does not have. So the hook also unsets such variables. It runs
// as a child of the backend process, so its own environment is what the
// Bash tool's commands inherit (give or take what the backend adds itself,
// which the keep-list covers).
//
// What the hook unsets, per kind of current.sh (see parseCurrent):
//
//	recorded   every variable in the hook's environment that the tab file
//	           does not export, except the keep-list
//	unrecorded the tab could not be recorded (the neutral file): every
//	           variable except the keep-list and the baseline
//	otherwise  nothing (no file, an unknown format): the command runs as it
//	           would without the hook, with the process's own environment
//
// Only names that are valid shell identifiers are ever put in a command;
// values are never read here.

const (
	namesPrefix = "# names:"
	neutralLine = "# cli-agent: unrecorded"
)

type kind int

const (
	kindUnknown kind = iota
	kindRecorded
	kindNeutral
)

// Neutral is the current.sh of a turn whose tab could not be recorded: a
// marker and no exports.
func Neutral() []byte { return []byte(neutralLine + "\n") }

// parseCurrent classifies a current.sh by its first line only (the rest may
// hold values with any text) and returns the names a recorded one exports.
func parseCurrent(b []byte) ([]string, kind) {
	line, _, _ := bytes.Cut(b, []byte("\n"))
	l := string(line)
	if l == neutralLine {
		return nil, kindNeutral
	}
	rest, ok := strings.CutPrefix(l, namesPrefix)
	if !ok {
		return nil, kindUnknown
	}
	var names []string
	for _, n := range strings.Fields(rest) {
		if validName(n) {
			names = append(names, n)
		}
	}
	return names, kindRecorded
}

// keep reports whether name is never unset: what the backend and the
// session need, and what a command cannot do without.
//   - Volatile names (shell bookkeeping, terminal and pane ids, SSH
//     connection details, cli-agent's own CLI_AGENT_* variables)
//   - the shell's special variables that are read-only or act when touched
//     (notRecorded: UID, SHELLOPTS, ...) and TERM
//   - CLAUDECODE and CLAUDE_*: the backend's own variables
//   - HOME, USER, LOGNAME, SHELL, TMPDIR, PATH: a command needs them even
//     when the tab's shell did not export them (PATH is the tab's own when
//     it has one)
func keep(name string) bool {
	if Volatile(name) || notRecorded[name] {
		return true
	}
	switch name {
	case "CLAUDECODE", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "PATH":
		return true
	}
	return strings.HasPrefix(name, "CLAUDE_")
}

// baseline: besides the keep-list, what a command still gets when its tab
// is unrecorded (locale included).
func baseline(name string) bool {
	return name == "LANG" || strings.HasPrefix(name, "LC_")
}

// Unsets is the sorted list of variables the hook unsets: the names in
// environ ("K=V" entries) as described above for the kind of current (the
// content of current.sh).
func Unsets(environ []string, current []byte) []string {
	tab, k := parseCurrent(current)
	if k == kindUnknown {
		return nil
	}
	var out []string
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || !validName(name) || keep(name) || slices.Contains(out, name) {
			continue
		}
		if k == kindNeutral && baseline(name) || k == kindRecorded && slices.Contains(tab, name) {
			continue
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
