package termctx

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// mainScopeNote ends the location line in main scope, where the backend
// runs in $HOME rather than in the shell's folder (spec §12.4).
const mainScopeNote = " Your tools run in $HOME, so use absolute paths."

// Location is the line every prompt starts with (spec §4.1, §12.4):
//
//	Shell location: /abs/cwd (git repo /abs/root, branch main).
//
// Without a git repo only the folder is given; when the branch can't be read
// only the repo. mainScope adds that the backend's tools run in $HOME. The
// paths are sanitized (no control characters) but not redacted, and the line
// does not count against the context caps.
func Location(cwd string, mainScope bool) string {
	var b strings.Builder
	b.WriteString("Shell location: " + clean(cwd))
	if root, branch, ok := GitHead(cwd); ok {
		b.WriteString(" (git repo " + clean(root))
		if branch != "" {
			b.WriteString(", branch " + clean(branch))
		}
		b.WriteString(")")
	}
	b.WriteString(".")
	if mainScope {
		b.WriteString(mainScopeNote)
	}
	return b.String()
}

// WithLocation puts the location line before the prompt (which may start
// with the terminal context).
func WithLocation(loc, prompt string) string {
	if loc == "" {
		return prompt
	}
	return loc + "\n" + prompt
}

// GitHead finds the git repo dir is in by walking up to the nearest ".git"
// and reads its HEAD directly; git is never run. A ".git" file (a worktree or
// a submodule) is followed through its "gitdir:" line. branch is the branch
// name, the first 7 characters of the commit on a detached HEAD, or "" when
// HEAD can't be read. ok is false outside a repo.
func GitHead(dir string) (root, branch string, ok bool) {
	for d := filepath.Clean(dir); ; {
		dotgit := filepath.Join(d, ".git")
		if fi, err := os.Stat(dotgit); err == nil {
			gitdir := dotgit
			if !fi.IsDir() {
				gitdir = followGitFile(dotgit)
			}
			return d, readHead(gitdir), true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", "", false
		}
		d = parent
	}
}

// followGitFile returns the git dir a ".git" file points to ("gitdir: X",
// X relative to the file's folder), or "" if it can't be read.
func followGitFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	gd, found := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	gd = strings.TrimSpace(gd)
	if !found || gd == "" {
		return ""
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(filepath.Dir(path), gd)
	}
	return gd
}

// readHead reads gitdir/HEAD: "ref: refs/heads/x" gives x, any other ref its
// full name, a commit hash its first 7 characters.
func readHead(gitdir string) string {
	if gitdir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(head, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if br, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return br
		}
		return ref
	}
	if len(head) >= 7 && strings.Trim(head, "0123456789abcdef") == "" {
		return head[:7]
	}
	return ""
}

// clean keeps s on one line without control characters: line breaks and
// tabs become spaces, other control characters (escapes) are dropped.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || r == ' ' || r == ' ':
			return -1
		}
		return r
	}, s)
}
