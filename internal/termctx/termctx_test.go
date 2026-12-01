package termctx

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTmuxSource(t *testing.T) {
	var gotName string
	var gotArgs []string
	run := func(_ context.Context, name string, args ...string) (string, error) {
		gotName, gotArgs = name, args
		return "line1\nline2\n\n  \n", nil
	}
	s := TmuxSource{Getenv: func(k string) string {
		if k == "TMUX" {
			return "/tmp/tmux-1/default,1,0"
		}
		return ""
	}, Run: run}
	out, ok, err := s.Capture(context.Background(), 50)
	if err != nil || !ok || out != "line1\nline2" {
		t.Fatalf("got %q %v %v", out, ok, err)
	}
	if gotName != "tmux" || strings.Join(gotArgs, " ") != "capture-pane -p -J -S -50" {
		t.Errorf("argv = %s %v", gotName, gotArgs)
	}
}

func TestTmuxSourceUnavailable(t *testing.T) {
	called := false
	s := TmuxSource{Getenv: func(string) string { return "" },
		Run: func(context.Context, string, ...string) (string, error) { called = true; return "", nil }}
	_, ok, err := s.Capture(context.Background(), 50)
	if ok || err != nil || called {
		t.Errorf("ok=%v err=%v called=%v", ok, err, called)
	}
}

func TestTmuxSourceError(t *testing.T) {
	s := TmuxSource{Getenv: func(string) string { return "x" },
		Run: func(context.Context, string, ...string) (string, error) { return "", errors.New("boom") }}
	if _, ok, err := s.Capture(context.Background(), 5); ok || err == nil {
		t.Errorf("ok=%v err=%v", ok, err)
	}
}

func TestLastCommandSource(t *testing.T) {
	out, ok, _ := LastCommandSource{Cmd: "make test", Exit: 2, Has: true}.Capture(context.Background(), 10)
	if !ok || out != "$ make test  (exit 2)" {
		t.Errorf("got %q %v", out, ok)
	}
	if _, ok, _ := (LastCommandSource{}).Capture(context.Background(), 10); ok {
		t.Error("expected unavailable")
	}
}

type fakeSrc struct {
	out   string
	ok    bool
	err   error
	calls int
}

func (f *fakeSrc) Name() string { return "fake" }
func (f *fakeSrc) Capture(context.Context, int) (string, bool, error) {
	f.calls++
	return f.out, f.ok, f.err
}

func TestBuild(t *testing.T) {
	ctx := context.Background()
	opts := Options{Enabled: true, MaxLines: 50, MaxBytes: 8192}

	t.Run("disabled", func(t *testing.T) {
		f := &fakeSrc{out: "x", ok: true}
		if got := Build(ctx, []Source{f}, Options{MaxLines: 5, MaxBytes: 100}); got != "" || f.calls != 0 {
			t.Errorf("got %q calls=%d", got, f.calls)
		}
	})
	t.Run("first available wins, skipping errors", func(t *testing.T) {
		a := &fakeSrc{err: errors.New("x")}
		b := &fakeSrc{ok: false}
		c := &fakeSrc{out: "from c", ok: true}
		d := &fakeSrc{out: "from d", ok: true}
		if got := Build(ctx, []Source{a, b, c, d}, opts); got != "from c" || d.calls != 0 {
			t.Errorf("got %q", got)
		}
	})
	t.Run("none available", func(t *testing.T) {
		if got := Build(ctx, []Source{&fakeSrc{}}, opts); got != "" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("redacts", func(t *testing.T) {
		got := Build(ctx, []Source{&fakeSrc{out: "FOO_TOKEN=abc", ok: true}}, opts)
		if got != "FOO_TOKEN=[REDACTED]" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("line cap", func(t *testing.T) {
		got := Build(ctx, []Source{&fakeSrc{out: "a\nb\nc\nd", ok: true}}, Options{Enabled: true, MaxLines: 2, MaxBytes: 100})
		if got != "…\nc\nd" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("byte cap at line boundary", func(t *testing.T) {
		got := Build(ctx, []Source{&fakeSrc{out: "aaaa\nbbbb\ncccc", ok: true}}, Options{Enabled: true, MaxLines: 50, MaxBytes: 8})
		if got != "…\ncccc" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("byte cap single long line is utf8 safe", func(t *testing.T) {
		got := Build(ctx, []Source{&fakeSrc{out: strings.Repeat("é", 20), ok: true}}, Options{Enabled: true, MaxLines: 50, MaxBytes: 11})
		if !utf8.ValidString(got) || !strings.HasPrefix(got, "…\n") || len(got)-len("…\n") > 11 {
			t.Errorf("got %q", got)
		}
	})
	t.Run("no truncation marker when it fits", func(t *testing.T) {
		got := Build(ctx, []Source{&fakeSrc{out: "a\nb", ok: true}}, Options{Enabled: true, MaxLines: 2, MaxBytes: 3})
		if got != "a\nb" {
			t.Errorf("got %q", got)
		}
	})
}

func TestWrap(t *testing.T) {
	if got := Wrap("", "hi"); got != "hi" {
		t.Errorf("got %q", got)
	}
	want := "Terminal context (recent output, may be truncated):\n```\nls\n```\n\nhi"
	if got := Wrap("ls", "hi"); got != want {
		t.Errorf("got %q", got)
	}
	got := Wrap("a\n```\nb", "hi")
	want = "Terminal context (recent output, may be truncated):\n````\na\n```\nb\n````\n\nhi"
	if got != want {
		t.Errorf("got %q", got)
	}
}

func tmuxEnv(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

func TestTmuxSourceUsesPane(t *testing.T) {
	var gotArgs []string
	run := func(_ context.Context, _ string, args ...string) (string, error) { gotArgs = args; return "x", nil }
	s := TmuxSource{Getenv: tmuxEnv(map[string]string{"TMUX": "s", "TMUX_PANE": "%7"}), Run: run}
	if _, _, err := s.Capture(context.Background(), 50); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(gotArgs, " "); got != "capture-pane -p -J -t %7 -S -50" {
		t.Errorf("args = %q", got)
	}
}

func TestTmuxSourceRespectsContext(t *testing.T) {
	s := TmuxSource{Getenv: tmuxEnv(map[string]string{"TMUX": "s"}),
		Run: func(ctx context.Context, _ string, _ ...string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, ok, err := s.Capture(ctx, 5); ok || err == nil || time.Since(start) > time.Second {
		t.Errorf("ok=%v err=%v after %v", ok, err, time.Since(start))
	}
}

func TestTmuxSourceDropsTypedLine(t *testing.T) {
	tests := []struct{ name, pane, msg, want string }{
		{"single", "out1\nout2\n$ ai why did it fail\n\n", "why did it fail", "out1\nout2"},
		{"not last line", "$ ai why did it fail\nout2\n", "why did it fail", "$ ai why did it fail\nout2"},
		{"no match", "out1\nout2\n", "why", "out1\nout2"},
		{"multi line", "out1\n$ ai first line\nsecond line\n", "first line\nsecond line", "out1"},
		{"empty msg", "out1\n$ ai\n", "", "out1\n$ ai"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := TmuxSource{Getenv: tmuxEnv(map[string]string{"TMUX": "s"}), Message: tc.msg,
				Run: func(context.Context, string, ...string) (string, error) { return tc.pane, nil }}
			got, ok, err := s.Capture(context.Background(), 50)
			if err != nil || !ok || got != tc.want {
				t.Errorf("got %q ok=%v err=%v want %q", got, ok, err, tc.want)
			}
		})
	}
}
