//go:build linux

package cli

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// ptyPair opens a pty: the test types into master, attach reads slave.
func ptyPair(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	s, err := os.OpenFile("/dev/pts/"+itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(); s.Close() })
	// drain the master so the slave never blocks on output
	go io.Copy(io.Discard, m)
	return m, s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func termios(t *testing.T, f *os.File) unix.Termios {
	t.Helper()
	tm, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return *tm
}

// safeBuf is a bytes.Buffer the test can read while attach writes.
type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safeBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type attachRig struct {
	t      *testing.T
	dir    *turnfile.Dir
	master *os.File
	slave  *os.File
	out    *safeBuf
	errs   *safeBuf
	opts   attachOpts
	out_   *turnfile.OutWriter
}

func newRig(t *testing.T) *attachRig {
	t.Helper()
	d, err := turnfile.Open(filepath.Join(t.TempDir(), "turn"))
	if err != nil {
		t.Fatal(err)
	}
	m, s := ptyPair(t)
	r := &attachRig{t: t, dir: d, master: m, slave: s, out: &safeBuf{}, errs: &safeBuf{}}
	w, err := d.CreateOut(77)
	if err != nil {
		t.Fatal(err)
	}
	r.out_ = w
	t.Cleanup(func() { w.Close() })
	r.opts = attachOpts{
		dir: d, key: []byte{0}, tty: s, out: r.out, errOut: r.errs,
		poll: 5 * time.Millisecond, grace: 100 * time.Millisecond,
		stop: func() { t.Error("unexpected stop") },
	}
	return r
}

func (r *attachRig) say(s string) {
	r.t.Helper()
	if _, err := r.out_.Write([]byte(s)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *attachRig) status(fn func(*turnfile.Status)) {
	r.t.Helper()
	if _, err := r.dir.Update(fn); err != nil {
		r.t.Fatal(err)
	}
}

func (r *attachRig) running(pid int) {
	r.status(func(s *turnfile.Status) { s.PID = pid; s.State = turnfile.Running })
}

func (r *attachRig) ended(code int) {
	r.status(func(s *turnfile.Status) { s.State = turnfile.Ended; s.Exit = code })
}

func (r *attachRig) type_(s string) {
	r.t.Helper()
	if _, err := r.master.WriteString(s); err != nil {
		r.t.Fatal(err)
	}
}

// start runs attach in the background; the result arrives on the channel.
func (r *attachRig) start() <-chan int {
	ch := make(chan int, 1)
	go func() { ch <- attach(r.opts) }()
	return ch
}

func (r *attachRig) wait(ch <-chan int) int {
	r.t.Helper()
	select {
	case rc := <-ch:
		return rc
	case <-time.After(5 * time.Second):
		r.t.Fatal("attach did not return")
		return -1
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// sigChild starts a process that records each SIGINT as a line in a file.
// It is the test binary itself: a shell would inherit an ignored SIGINT from
// a non-interactive parent and could not trap it.
func sigChild(t *testing.T) (pid int, file string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "sigs")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSigChild$")
	cmd.Env = append(os.Environ(), "ATTACH_SIG_CHILD="+file)
	ready, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	buf := make([]byte, 6)
	if _, err := io.ReadFull(ready, buf); err != nil { // "ready\n"
		t.Fatal(err)
	}
	return cmd.Process.Pid, file
}

func TestHelperSigChild(t *testing.T) {
	file := os.Getenv("ATTACH_SIG_CHILD")
	if file == "" {
		t.Skip("helper process")
	}
	ch := make(chan os.Signal, 8)
	signal.Notify(ch, syscall.SIGINT)
	os.Stdout.WriteString("ready\n")
	for range ch {
		f, _ := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		f.WriteString("INT\n")
		f.Close()
	}
}

func lines(file string) int {
	b, _ := os.ReadFile(file)
	return strings.Count(string(b), "\n")
}

func TestAttachReplaysFromSeenAndPassesExitCode(t *testing.T) {
	r := newRig(t)
	r.say("hello world\n")
	r.ended(3)
	if err := r.dir.SaveSeen(6, 77); err != nil {
		t.Fatal(err)
	}
	rc := r.wait(r.start())
	if rc != 3 {
		t.Errorf("rc = %d, want the turn's 3", rc)
	}
	if got := r.out.String(); got != "world\n" {
		t.Errorf("output %q, want %q", got, "world\n")
	}
	if got, id := r.dir.Seen(); got != 12 || id != 77 {
		t.Errorf("seen = %d,%d, want 12,77", got, id)
	}
}

// A "seen" left by an earlier turn must not skip the start of this one.
func TestAttachSeenFromAnotherTurnReplaysFromStart(t *testing.T) {
	r := newRig(t)
	r.say("hello world\n")
	r.ended(0)
	if err := r.dir.SaveSeen(6, 5); err != nil { // id 5, the rig's turn is 77
		t.Fatal(err)
	}
	r.wait(r.start())
	if got := r.out.String(); got != "hello world\n" {
		t.Errorf("output %q, want the whole reply", got)
	}
}

func TestAttachReplayShowsDropMarker(t *testing.T) {
	r := newRig(t)
	line := strings.Repeat("x", 1023) + "\n"
	for i := 0; i < 11*1024; i++ { // 11 MB: more than the cap keeps
		r.say(line)
	}
	r.ended(0)
	if rc := r.wait(r.start()); rc != 0 {
		t.Errorf("rc = %d", rc)
	}
	if !strings.HasPrefix(r.out.String(), turnfile.DropNotice) {
		t.Errorf("output does not start with the drop notice (len %d)", len(r.out.String()))
	}
}

func TestAttachFollowsUntilEnd(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	r.say("one\n")
	ch := r.start()
	waitUntil(t, "first output", func() bool { return r.out.String() == "one\n" })
	r.say("two\n")
	waitUntil(t, "second output", func() bool { return r.out.String() == "one\ntwo\n" })
	r.say("three\n")
	r.ended(7)
	if rc := r.wait(ch); rc != 7 {
		t.Errorf("rc = %d, want 7", rc)
	}
	if got := r.out.String(); got != "one\ntwo\nthree\n" {
		t.Errorf("output %q", got)
	}
	st, _ := r.dir.Status()
	if st.Detached {
		t.Error("detached still set after the turn ended")
	}
}

func TestAttachClearsDetachedOnEntry(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	r.status(func(s *turnfile.Status) { s.Detached = true })
	ch := r.start()
	waitUntil(t, "detached cleared", func() bool {
		st, _ := r.dir.Status()
		return !st.Detached
	})
	r.ended(0)
	r.wait(ch)
}

func TestAttachToggleDetachesAndExits10(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	r.say("abc")
	ch := r.start()
	waitUntil(t, "replay", func() bool { return r.out.String() == "abc" })
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x00")
	if rc := r.wait(ch); rc != 10 {
		t.Errorf("rc = %d, want 10", rc)
	}
	st, _ := r.dir.Status()
	if !st.Detached {
		t.Error("detached not set")
	}
	if got, id := r.dir.Seen(); got != 3 || id != 77 {
		t.Errorf("seen = %d,%d, want 3,77", got, id)
	}
}

func TestAttachCustomMultiByteKey(t *testing.T) {
	r := newRig(t)
	r.opts.key = []byte("\x1b[27;5;32~")
	r.running(os.Getpid())
	ch := r.start()
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x1b[27;5;")
	time.Sleep(30 * time.Millisecond)
	r.type_("32~")
	if rc := r.wait(ch); rc != 10 {
		t.Errorf("rc = %d, want 10", rc)
	}
}

func TestAttachSemanticMarks(t *testing.T) {
	r := newRig(t)
	r.opts.semantic = true
	r.running(os.Getpid())
	r.say("hi\n")
	ch := r.start()
	waitUntil(t, "replay", func() bool { return strings.Contains(r.out.String(), "hi\n") })
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x00")
	r.wait(ch)
	if got, want := r.out.String(), "\x1b]133;C\a"+"hi\n"+"\x1b]133;D;0\a"; got != want {
		t.Errorf("toggle output %q, want %q", got, want)
	}

	r2 := newRig(t)
	r2.opts.semantic = true
	r2.say("hi\n")
	r2.ended(4)
	r2.wait(r2.start())
	if got, want := r2.out.String(), "\x1b]133;C\a"+"hi\n"+"\x1b]133;D;4\a"; got != want {
		t.Errorf("end output %q, want %q", got, want)
	}
}

func TestAttachCtrlCSignalsTheTurn(t *testing.T) {
	r := newRig(t)
	pid, file := sigChild(t)
	r.running(pid)
	ch := r.start()
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x03")
	waitUntil(t, "first SIGINT", func() bool { return lines(file) == 1 })
	r.type_("\x03")
	waitUntil(t, "second SIGINT", func() bool { return lines(file) == 2 })
	r.type_("\x00")
	r.wait(ch)
}

func TestAttachDiscardsOtherBytes(t *testing.T) {
	r := newRig(t)
	pid, file := sigChild(t)
	r.running(pid)
	ch := r.start()
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("hello\r\x04\x1c\x7f")
	time.Sleep(100 * time.Millisecond)
	r.type_("\x00")
	r.wait(ch)
	if n := lines(file); n != 0 {
		t.Errorf("turn got %d signals from plain bytes", n)
	}
	if got := r.out.String(); got != "" {
		t.Errorf("typed bytes reached the output: %q", got)
	}
}

func TestAttachRawModeWhileAttachedAndRestoredAfter(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	before := termios(t, r.slave)
	ch := r.start()
	waitUntil(t, "raw mode", func() bool {
		tm := termios(t, r.slave)
		return tm.Lflag&(unix.ICANON|unix.ECHO|unix.ISIG) == 0
	})
	r.type_("\x00")
	r.wait(ch)
	if after := termios(t, r.slave); after != before {
		t.Errorf("tty not restored:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestAttachRestoresTTYOnSIGTERM(t *testing.T) {
	r := newRig(t)
	sigs := make(chan os.Signal, 1)
	r.opts.signals = sigs
	r.running(os.Getpid())
	before := termios(t, r.slave)
	ch := r.start()
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	sigs <- syscall.SIGTERM
	if rc := r.wait(ch); rc != 128+int(syscall.SIGTERM) {
		t.Errorf("rc = %d, want 143", rc)
	}
	if after := termios(t, r.slave); after != before {
		t.Error("tty not restored after SIGTERM")
	}
}

type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) { panic("boom") }

func TestAttachRestoresTTYOnPanic(t *testing.T) {
	r := newRig(t)
	r.opts.out = panicWriter{}
	r.running(os.Getpid())
	r.say("x")
	before := termios(t, r.slave)
	func() {
		defer func() { recover() }()
		attach(r.opts)
	}()
	if after := termios(t, r.slave); after != before {
		t.Error("tty not restored after a panic")
	}
}

func TestAttachCtrlZRestoresTTYThenStops(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	before := termios(t, r.slave)
	stopped := make(chan unix.Termios, 1)
	r.opts.stop = func() { stopped <- termios(t, r.slave) }
	ch := r.start()
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x1a")
	select {
	case at := <-stopped:
		if at != before {
			t.Error("tty not restored when stopping")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stop not called")
	}
	// after "continuing" attach is raw again and still works
	waitUntil(t, "raw again", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x00")
	if rc := r.wait(ch); rc != 10 {
		t.Errorf("rc = %d, want 10", rc)
	}
}

func TestAttachNoStatusAndNoPidEndsAfterGrace(t *testing.T) {
	r := newRig(t)
	before := termios(t, r.slave)
	start := time.Now()
	rc := r.wait(r.start())
	if rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	if time.Since(start) < r.opts.grace {
		t.Error("gave up before the grace period")
	}
	if !strings.Contains(r.errs.String(), "turn") {
		t.Errorf("no explanation on stderr: %q", r.errs.String())
	}
	if termios(t, r.slave) != before {
		t.Error("tty not restored")
	}
}

func TestAttachDeadPidEnds(t *testing.T) {
	r := newRig(t)
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	r.running(cmd.Process.Pid) // reaped: dead
	r.say("partial\n")
	rc := r.wait(r.start())
	if rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	if r.out.String() != "partial\n" {
		t.Errorf("output %q: what was written must still be shown", r.out.String())
	}
}
