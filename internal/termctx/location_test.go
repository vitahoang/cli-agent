package termctx

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// realTemp is t.TempDir with symlinks resolved (macOS /var → /private/var).
func realTemp(t *testing.T) string {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const hash = "0123456789abcdef0123456789abcdef01234567"

func TestGitHead(t *testing.T) {
	d := realTemp(t)
	// a normal repo on branch main, with a nested folder
	repo := filepath.Join(d, "repo")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	mkdir(t, filepath.Join(repo, "src", "deep"))
	// a branch name with a slash
	slash := filepath.Join(d, "slash")
	write(t, filepath.Join(slash, ".git", "HEAD"), "ref: refs/heads/feat/x\n")
	// a detached HEAD
	det := filepath.Join(d, "detached")
	write(t, filepath.Join(det, ".git", "HEAD"), hash+"\n")
	// a worktree: .git is a file pointing (relatively) into repo/.git/worktrees/wt
	wt := filepath.Join(d, "wt")
	write(t, filepath.Join(repo, ".git", "worktrees", "wt", "HEAD"), "ref: refs/heads/topic\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: ../repo/.git/worktrees/wt\n")
	mkdir(t, filepath.Join(wt, "sub"))
	// a submodule with an absolute gitdir and a detached HEAD
	sub := filepath.Join(d, "sub")
	write(t, filepath.Join(repo, ".git", "modules", "m", "HEAD"), hash+"\n")
	write(t, filepath.Join(sub, ".git"), "gitdir: "+filepath.Join(repo, ".git", "modules", "m")+"\n")
	// a .git file whose gitdir is missing: a repo, branch unknown
	broken := filepath.Join(d, "broken")
	write(t, filepath.Join(broken, ".git"), "gitdir: /nonexistent/x\n")
	// no repo at all
	plain := filepath.Join(d, "plain", "a")
	mkdir(t, plain)

	for _, c := range []struct {
		dir, root, branch string
		ok                bool
	}{
		{repo, repo, "main", true},
		{filepath.Join(repo, "src", "deep"), repo, "main", true},
		{slash, slash, "feat/x", true},
		{det, det, "0123456", true},
		{wt, wt, "topic", true},
		{filepath.Join(wt, "sub"), wt, "topic", true},
		{sub, sub, "0123456", true},
		{broken, broken, "", true},
		{plain, "", "", false},
	} {
		root, branch, ok := GitHead(c.dir)
		if root != c.root || branch != c.branch || ok != c.ok {
			t.Errorf("GitHead(%s) = %q, %q, %v; want %q, %q, %v", c.dir, root, branch, ok, c.root, c.branch, c.ok)
		}
	}
}

func TestLocationLine(t *testing.T) {
	d := realTemp(t)
	repo := filepath.Join(d, "repo")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	mkdir(t, filepath.Join(repo, "src"))
	plain := filepath.Join(d, "plain")
	mkdir(t, plain)
	src := filepath.Join(repo, "src")

	for _, c := range []struct {
		cwd  string
		main bool
		want string
	}{
		{src, false, "Shell location: " + src + " (git repo " + repo + ", branch main)."},
		{src, true, "Shell location: " + src + " (git repo " + repo + ", branch main). Your tools run in $HOME, so use absolute paths."},
		{plain, false, "Shell location: " + plain + "."},
		{plain, true, "Shell location: " + plain + ". Your tools run in $HOME, so use absolute paths."},
	} {
		if got := Location(c.cwd, c.main); got != c.want {
			t.Errorf("Location(%s, %v)\n got %q\nwant %q", c.cwd, c.main, got, c.want)
		}
	}
}

func TestLocationUnknownBranchAndSanitized(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder names cannot hold control characters")
	}
	d := realTemp(t)
	repo := filepath.Join(d, "re\npo\x1b[31m")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/bad\x07name\n")
	got := Location(repo, false)
	want := "Shell location: " + d + "/re po[31m (git repo " + d + "/re po[31m, branch badname)."
	if got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
	broken := filepath.Join(d, "broken")
	write(t, filepath.Join(broken, ".git"), "nonsense")
	if got, want := Location(broken, false), "Shell location: "+broken+" (git repo "+broken+")."; got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
}

// The location line goes first, before the terminal context.
func TestWithLocation(t *testing.T) {
	p := Wrap("ctx", "msg")
	if got := WithLocation("Shell location: /x.", p); got != "Shell location: /x.\n"+p {
		t.Fatalf("got %q", got)
	}
	if got := WithLocation("", "msg"); got != "msg" {
		t.Fatalf("got %q", got)
	}
}
