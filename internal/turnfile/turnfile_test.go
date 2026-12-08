package turnfile

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func skipWindowsModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
}

func TestTabDirSanitisesID(t *testing.T) {
	got, ok := TabDir("/run/x", "123:/dev/pts/4")
	if !ok || got != filepath.Join("/run/x", "turns", "123-dev_pts_4") {
		t.Fatalf("got %q %v", got, ok)
	}
	for _, bad := range []string{"", "abc:/dev/tty", "0:/dev/tty", "../../x:y", "12"} {
		if p, ok := TabDir("/run/x", bad); ok {
			t.Errorf("TabDir(%q) = %q, want refusal", bad, p)
		}
	}
}

func TestOpenCreatesPrivateDir(t *testing.T) {
	skipWindowsModes(t)
	p := filepath.Join(t.TempDir(), "turns", "1-tty")
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if m := mode(t, d.Path()); m != 0o700 {
		t.Errorf("dir mode %v, want 0700", m)
	}
	if m := mode(t, filepath.Dir(p)); m != 0o700 {
		t.Errorf("parent mode %v, want 0700", m)
	}
}

func TestOpenTightensExistingDir(t *testing.T) {
	skipWindowsModes(t)
	p := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); err != nil {
		t.Fatal(err)
	}
	if m := mode(t, p); m != 0o700 {
		t.Errorf("mode %v, want 0700", m)
	}
}

func TestOpenRefusesSymlink(t *testing.T) {
	skipWindowsModes(t)
	root := t.TempDir()
	target := filepath.Join(root, "elsewhere")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link); err == nil {
		t.Fatal("opened a symlinked folder")
	}
}

func TestStatusRoundTripAndModes(t *testing.T) {
	skipWindowsModes(t)
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	st, err := d.Update(func(s *Status) {
		s.PID, s.State, s.Started, s.Step = 42, Running, 1000, "thinking"
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Status()
	if err != nil || got != st {
		t.Fatalf("got %+v, %v; want %+v", got, err, st)
	}
	if got.PID != 42 || got.State != Running || got.Started != 1000 || got.Step != "thinking" || got.Detached {
		t.Fatalf("fields: %+v", got)
	}
	if m := mode(t, d.StatusPath()); m != 0o600 {
		t.Errorf("status.json mode %v, want 0600", m)
	}
	ents, _ := os.ReadDir(d.Path())
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
	// the documented keys are what a shell or another process may read
	b, _ := os.ReadFile(d.StatusPath())
	for _, k := range []string{`"pid"`, `"state"`, `"started"`, `"step"`, `"exit"`, `"detached"`} {
		if !bytes.Contains(b, []byte(k)) {
			t.Errorf("status.json lacks %s: %s", k, b)
		}
	}
}

func TestStatusMissing(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	if _, err := d.Status(); !os.IsNotExist(err) {
		t.Fatalf("err = %v, want not-exist", err)
	}
}

// attach sets detached while the turn process updates the step: neither may
// undo the other.
func TestUpdateAndSetDetachedDoNotLoseEachOther(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	d.Update(func(s *Status) { s.State, s.Step = Running, "thinking" })
	if _, _, err := d.TryDetach(); err != nil {
		t.Fatal(err)
	}
	d.Update(func(s *Status) { s.Step = "Bash: ls" })
	got, _ := d.Status()
	if !got.Detached || got.Step != "Bash: ls" || got.State != Running {
		t.Fatalf("got %+v", got)
	}
}

func TestOutWriterModeAndSimpleRead(t *testing.T) {
	skipWindowsModes(t)
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, err := d.CreateOut(1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if m := mode(t, d.OutPath()); m != 0o600 {
		t.Errorf("out mode %v, want 0600", m)
	}
	w.Write([]byte("hello "))
	w.Write([]byte("world\n"))
	c, err := d.ReadOut(0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(c.Data) != "hello world\n" || c.Next != 12 || c.Dropped {
		t.Fatalf("%+v", c)
	}
	// replay from an offset: byte exact
	c, _ = d.ReadOut(6, 0, false)
	if string(c.Data) != "world\n" || c.Next != 12 {
		t.Fatalf("from 6: %+v", c)
	}
	// nothing new
	c, _ = d.ReadOut(12, 0, false)
	if len(c.Data) != 0 || c.Next != 12 {
		t.Fatalf("from end: %+v", c)
	}
	w.Write([]byte("more"))
	c, _ = d.ReadOut(12, 0, false)
	if string(c.Data) != "more" || c.Next != 16 {
		t.Fatalf("follow: %+v", c)
	}
}

func TestOutRefusesSymlink(t *testing.T) {
	skipWindowsModes(t)
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	victim := filepath.Join(t.TempDir(), "victim")
	os.WriteFile(victim, []byte("keep"), 0o600)
	if err := os.Symlink(victim, d.OutPath()); err != nil {
		t.Fatal(err)
	}
	if w, err := d.CreateOut(1); err == nil {
		w.Close()
		t.Fatal("created out through a symlink")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("victim overwritten: %q", b)
	}
}

func TestReadOutMissing(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	c, err := d.ReadOut(0, 0, false)
	if err != nil || len(c.Data) != 0 || c.Next != 0 {
		t.Fatalf("%+v %v", c, err)
	}
}

// numbered lines of fixed width: line i is "%04d xxxxxxxx\n" (14 bytes).
func lines(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		b.WriteString(strings.Repeat("0", 4-len(itoa(i))) + itoa(i) + " xxxxxxxx\n")
	}
	return b.String()
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	s := ""
	for ; i > 0; i /= 10 {
		s = string(rune('0'+i%10)) + s
	}
	return s
}

func TestCapKeepsNewestAndMarksDrop(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, err := d.createOut(1000, 1) // cap: 1000 bytes
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	all := lines(0, 200) // 2800 bytes
	for i := 0; i < len(all); i += 14 {
		w.Write([]byte(all[i : i+14]))
	}
	fi, _ := os.Stat(d.OutPath())
	if fi.Size() > int64(1000+headerLen) {
		t.Fatalf("file is %d bytes, cap is 1000 (+%d header)", fi.Size(), headerLen)
	}
	c, err := d.ReadOut(0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Dropped || c.Next != int64(len(all)) {
		t.Fatalf("dropped=%v next=%d want %d", c.Dropped, c.Next, len(all))
	}
	body, ok := strings.CutPrefix(string(c.Data), DropNotice+"\n")
	if !ok {
		t.Fatalf("no drop line first: %.60q", c.Data)
	}
	if !strings.HasSuffix(all, body) || len(body) > 1000 || len(body) < 500 {
		t.Fatalf("kept %d bytes, not the newest of the stream", len(body))
	}
	// the newest line is intact
	if !strings.HasSuffix(body, "0199 xxxxxxxx\n") {
		t.Fatalf("tail: %q", body[len(body)-30:])
	}
}

func TestCapOffsetsStayLogical(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.createOut(1000, 1)
	defer w.Close()
	all := lines(0, 200)
	// a watcher saw the first 700 bytes, then looked away while the cap dropped them
	w.Write([]byte(all[:700]))
	c, _ := d.ReadOut(0, 0, false)
	seen := c.Next
	if seen != 700 || c.Dropped {
		t.Fatalf("%+v", c)
	}
	w.Write([]byte(all[700:1100])) // still fits? 1100 > 1000: compacts
	c, _ = d.ReadOut(seen, 0, false)
	if c.Dropped {
		// seen (700) is inside the kept range only if the base is <= 700
		t.Fatalf("bytes after 'seen' were kept, nothing unseen was dropped: %+v", c)
	}
	if string(c.Data) != all[700:1100] || c.Next != 1100 {
		t.Fatalf("replay from seen: got %d bytes next=%d", len(c.Data), c.Next)
	}
	// a long absence: what is unseen is partly gone
	w.Write([]byte(all[1100:]))
	c, _ = d.ReadOut(seen, 0, false)
	if !c.Dropped || c.Next != int64(len(all)) {
		t.Fatalf("%+v", c)
	}
	// a watcher that is up to date never sees the marker
	c, _ = d.ReadOut(int64(len(all)), 0, false)
	if c.Dropped || len(c.Data) != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestDropNoticeIsDimWithColour(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.createOut(100, 1)
	defer w.Close()
	w.Write([]byte(lines(0, 30)))
	c, _ := d.ReadOut(0, 0, true)
	if !strings.HasPrefix(string(c.Data), "\x1b[2m"+DropNotice+"\x1b[0m\n") {
		t.Fatalf("%.50q", c.Data)
	}
	c, _ = d.ReadOut(0, 0, false)
	if !strings.HasPrefix(string(c.Data), DropNotice+"\n") || strings.Contains(string(c.Data), "\x1b") {
		t.Fatalf("%.50q", c.Data)
	}
}

func TestCapSingleHugeWrite(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.createOut(1000, 1)
	defer w.Close()
	all := lines(0, 500) // 7000 bytes in one write
	if n, err := w.Write([]byte(all)); err != nil || n != len(all) {
		t.Fatalf("n=%d err=%v", n, err)
	}
	c, _ := d.ReadOut(0, 0, false)
	body := strings.TrimPrefix(string(c.Data), DropNotice+"\n")
	if !c.Dropped || c.Next != 7000 || !strings.HasSuffix(all, body) || len(body) > 1000 {
		t.Fatalf("dropped=%v next=%d len=%d", c.Dropped, c.Next, len(body))
	}
}

func TestConcurrentUpdatesKeepEveryField(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no file lock on Windows; background turns are unix only")
	}
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	d.Update(func(s *Status) { s.State = Running })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			d.TryDetach()
		}
	}()
	for i := 0; i < 50; i++ {
		d.Update(func(s *Status) { s.Step = "s" })
	}
	<-done
	got, _ := d.Status()
	if !got.Detached || got.Step != "s" || got.State != Running {
		t.Fatalf("%+v", got)
	}
}

// Nothing is dropped beyond what the cap needs: the kept part is exactly the
// newest bytes, with no line alignment (an up-to-date reader must never miss
// bytes it has not seen).
func TestCompactionKeepsExactlyTheNewestBytes(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.createOut(1000, 1)
	defer w.Close()
	all := strings.Repeat(strings.Repeat("a", 99)+"\n", 11)[:1008] // lines of 100 bytes
	w.Write([]byte(all[:999]))
	w.Write([]byte(all[999:]))
	c, _ := d.ReadOut(0, 0, false)
	body := strings.TrimPrefix(string(c.Data), DropNotice+"\n")
	if !c.Dropped || len(body) != 500 || !strings.HasSuffix(all, body) {
		t.Fatalf("dropped=%v kept %d", c.Dropped, len(body))
	}
}

// A seen offset from another turn (a different turn id) is not trusted: the
// output replays from the start. A seen past the end does the same.
func TestStaleSeenReplaysFromStart(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.CreateOut(7)
	defer w.Close()
	w.Write([]byte("0123456789"))
	c, _ := d.ReadOut(4, 7, false)
	if string(c.Data) != "456789" || c.TurnID != 7 {
		t.Fatalf("same turn: %+v", c)
	}
	c, _ = d.ReadOut(4, 6, false) // seen belongs to turn 6
	if string(c.Data) != "0123456789" || c.Next != 10 || c.TurnID != 7 {
		t.Fatalf("other turn: %+v", c)
	}
	c, _ = d.ReadOut(4, 0, false) // 0: the caller has no turn id to compare
	if string(c.Data) != "456789" {
		t.Fatalf("no id: %+v", c)
	}
	c, _ = d.ReadOut(99, 7, false) // past the end
	if string(c.Data) != "0123456789" || c.Dropped {
		t.Fatalf("seen > end: %+v", c)
	}
	// a new turn replaces out: its id is in the header. The old writer is
	// closed first, as it is when a turn ends (Windows refuses the rename
	// while it is open).
	w.Close()
	w2, err := d.CreateOut(8)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	w2.Write([]byte("xy"))
	c, _ = d.ReadOut(2, 7, false)
	if string(c.Data) != "xy" || c.TurnID != 8 {
		t.Fatalf("after a new turn: %+v", c)
	}
}

// A reader polling while the writer compacts sees a consistent stream: the
// bytes it gets are the stream's bytes at the logical offsets it is told.
func TestReaderDuringCompaction(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses to replace a file a reader holds open; background turns are unix only")
	}
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.createOut(200, 1)
	defer w.Close()
	const total = 20000
	at := func(i int64) byte { return byte('a' + (i*7+i/13)%26) } // not periodic with the cap
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := int64(0); i < total; i += 7 {
			chunk := make([]byte, 7)
			for j := range chunk {
				chunk[j] = at(i + int64(j))
			}
			if _, err := w.Write(chunk); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	var seen int64
	check := func() {
		c, err := d.ReadOut(seen, 1, false)
		if err != nil {
			t.Error(err)
			return
		}
		data := c.Data
		if c.Dropped {
			data = bytes.TrimPrefix(data, []byte(DropNotice+"\n"))
		}
		start := c.Next - int64(len(data))
		for j, b := range data {
			if b != at(start+int64(j)) {
				t.Errorf("byte at logical offset %d is %q, want %q", start+int64(j), b, at(start+int64(j)))
				return
			}
		}
		if !c.Dropped && start != seen {
			t.Errorf("chunk starts at %d, asked %d", start, seen)
		}
		seen = c.Next
	}
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		check()
	}
	check()
	if seen != total+(7-total%7)%7 {
		t.Errorf("final offset %d", seen)
	}
}

func TestWriteAfterCloseFails(t *testing.T) {
	d, _ := Open(filepath.Join(t.TempDir(), "t"))
	w, _ := d.CreateOut(1)
	w.Close()
	if _, err := w.Write([]byte("x")); err == nil {
		t.Fatal("write after close succeeded")
	}
}
