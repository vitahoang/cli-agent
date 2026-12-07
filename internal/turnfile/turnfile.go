// Package turnfile is the per-tab turn folder of a background turn (ADR 0006).
//
// A turn running detached from its terminal writes into a folder the shell
// side (the attach process, the status line) reads:
//
//	<runtime dir>/turns/<tab key>/
//	  out          the rendered output of the turn (capped, see below)
//	  status.json  what the turn is doing: written atomically, small
//	  status.lock  serialises the read-modify-write of status.json
//
// The folder is mode 0700 and its files 0600: tool output can hold secrets.
// A symlink in the folder's place or as one of its files is refused. The tab
// key is the sanitised "<shell pid>-<tty>" of envtab (TabDir).
//
// # status.json
//
// {"pid":N,"state":"waiting|running|ended","started":UNIXSECS,"step":"…",
// "exit":N,"detached":bool}. pid is the turn process (what Ctrl+C is sent
// to), started its start time, step the current step in words (render.Stepper),
// exit the turn's exit code once state is "ended" (0 before), detached whether
// the user sent the turn to the background. Two processes write the file:
// the turn (state, step, exit) and attach (detached). Both go through Update,
// which takes status.lock, so neither undoes the other's change.
//
// # out, the cap and offsets
//
// out holds the turn's rendered bytes, exactly as the renderer wrote them.
// Offsets, such as the "seen" position of an attach, are LOGICAL: the number
// of bytes the turn has written since it started. They only ever grow, and a
// cap never renumbers them.
//
// The file is a 16 byte header (a magic and the logical offset "base" of the
// first body byte) followed by the body. Until the output reaches MaxOut
// bytes base is 0 and the body is the whole output. When a write would take
// the body past MaxOut, the writer rewrites the file (a temp file, renamed
// over out, so a reader sees the old or the new file) keeping only the
// newest MaxOut/2 bytes, moved forward to a line boundary, and raises base by
// what it dropped. So the body never exceeds MaxOut, a rewrite happens at
// most once per MaxOut/2 bytes written, and the oldest output goes first.
//
// A reader asks for the output from a logical offset (Dir.ReadOut). When the
// offset is below base, the bytes in between are gone: the reader returns the
// body from base with a dim "… earlier output dropped" line in front
// (Chunk.Dropped). A reader that is up to date never sees the line. Chunk.Next
// is the logical offset after the bytes returned, to be passed back as the
// next "seen". Readers open the file once and read it through that one
// handle, so a rewrite in between cannot mix two versions.
package turnfile

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

// MaxOut is the most bytes of output a turn keeps (spec §7.14).
const MaxOut = 10 << 20

// DropNotice is the line that starts a replay whose beginning was dropped.
const DropNotice = "… earlier output dropped"

const (
	outName    = "out"
	statusName = "status.json"
	lockName   = "status.lock"

	magic     = "CAOUT01\n"
	headerLen = len(magic) + 8
)

// State is where a turn is in its life.
type State string

const (
	// Waiting: the turn waits for another turn (the conversation lock, or
	// the daemon's queue).
	Waiting State = "waiting"
	// Running: the turn is in progress.
	Running State = "running"
	// Ended: the turn is over; Status.Exit is its exit code.
	Ended State = "ended"
)

// Status is the content of status.json.
type Status struct {
	PID      int    `json:"pid"`
	State    State  `json:"state"`
	Started  int64  `json:"started"` // Unix seconds
	Step     string `json:"step"`
	Exit     int    `json:"exit"`
	Detached bool   `json:"detached"`
}

// TabDir is the folder of a tab's turn under the runtime dir, for a tab id
// "<shell pid>:<tty>" (envtab.TabKey). ok is false for an invalid id.
func TabDir(runtimeDir, tabID string) (string, bool) {
	key, ok := envtab.TabKey(tabID)
	if !ok {
		return "", false
	}
	return filepath.Join(runtimeDir, "turns", key), true
}

// Dir is an opened turn folder.
type Dir struct{ path string }

// Open creates the folder (and its parents) with mode 0700, or makes an
// existing one 0700. A symlink in its place is refused.
func Open(path string) (*Dir, error) {
	if err := envtab.EnsureDir(path); err != nil {
		return nil, err
	}
	return &Dir{path: path}, nil
}

// Path is the folder. OutPath and StatusPath are its two files.
func (d *Dir) Path() string       { return d.path }
func (d *Dir) OutPath() string    { return filepath.Join(d.path, outName) }
func (d *Dir) StatusPath() string { return filepath.Join(d.path, statusName) }

// Status reads status.json; the error satisfies os.IsNotExist when the turn
// has not written one yet.
func (d *Dir) Status() (Status, error) { return ReadStatus(d.StatusPath()) }

// ReadStatus reads the status.json at path.
func ReadStatus(path string) (Status, error) {
	var s Status
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return Status{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Update applies fn to the current status (zero when there is none) and
// writes the result atomically, under status.lock. It returns what it wrote.
func (d *Dir) Update(fn func(*Status)) (Status, error) {
	unlock, err := d.lock()
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	s, err := d.Status()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s = Status{} // unreadable (cut short, corrupt): start again
	}
	fn(&s)
	b, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	return s, envtab.WriteAtomic(d.path, statusName, append(b, '\n'))
}

// SetDetached records that the turn was sent to the background (or back).
func (d *Dir) SetDetached(v bool) error {
	_, err := d.Update(func(s *Status) { s.Detached = v })
	return err
}

func (d *Dir) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(d.path, lockName), os.O_RDWR|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil // closing releases the lock
}

// OutWriter is the capped writer of out. It is safe for concurrent use.
type OutWriter struct {
	d    *Dir
	cap  int
	mu   sync.Mutex
	f    *os.File
	base int64 // logical offset of the first body byte
	size int64 // body bytes in the file
}

// CreateOut starts a new out (an existing one is replaced), 0600, capped at
// MaxOut. A symlink in its place is refused.
func (d *Dir) CreateOut() (*OutWriter, error) { return d.createOut(MaxOut) }

func (d *Dir) createOut(limit int) (*OutWriter, error) {
	if fi, err := os.Lstat(d.OutPath()); err == nil && !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", d.OutPath())
	}
	w := &OutWriter{d: d, cap: limit}
	if err := w.rewrite(0, nil); err != nil {
		return nil, err
	}
	return w, nil
}

// rewrite replaces out by a file with the given base and body, through a
// temp file and a rename, and reopens it for appending.
func (w *OutWriter) rewrite(base int64, body []byte) error {
	var h [headerLen]byte
	copy(h[:], magic)
	binary.BigEndian.PutUint64(h[len(magic):], uint64(base))
	if err := envtab.WriteAtomic(w.d.path, outName, append(h[:], body...)); err != nil {
		return err
	}
	f, err := os.OpenFile(w.d.OutPath(), os.O_RDWR|os.O_APPEND|noFollow, 0o600)
	if err != nil {
		return err
	}
	if w.f != nil {
		w.f.Close()
	}
	w.f, w.base, w.size = f, base, int64(len(body))
	return nil
}

// Write appends p to the output, dropping the oldest bytes first when the
// cap would be passed (see the package comment). It reports len(p) bytes
// written unless the file cannot be written.
func (w *OutWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.size+int64(len(p)) <= int64(w.cap) {
		n, err := w.f.Write(p)
		w.size += int64(n)
		return n, err
	}
	// Keep the newest cap/2 bytes of what was there plus p.
	keep := w.cap / 2
	var tail []byte
	if len(p) < keep {
		old := make([]byte, keep-len(p))
		if int64(len(old)) > w.size {
			old = old[:w.size]
		}
		if _, err := w.f.ReadAt(old, int64(headerLen)+w.size-int64(len(old))); err != nil && err != io.EOF {
			return 0, err
		}
		tail = append(old, p...)
	} else {
		tail = p[len(p)-keep:]
	}
	end := w.base + w.size + int64(len(p))
	if i := bytes.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
		tail = tail[i+1:] // start on a line boundary
	}
	if err := w.rewrite(end-int64(len(tail)), tail); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close closes the file; the output stays for readers.
func (w *OutWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// Chunk is what ReadOut found.
type Chunk struct {
	// Data is the output from the requested offset on, led by the dim
	// DropNotice line when Dropped.
	Data []byte
	// Next is the logical offset after Data's output bytes: the "seen" for
	// the next call.
	Next int64
	// Dropped: output between the requested offset and the oldest byte still
	// kept was dropped by the cap.
	Dropped bool
}

// ReadOut returns the output from logical offset seen to the end of out as it
// is now. color says whether the drop line is dimmed. A missing out is empty.
// An offset past the end (a stale one, from an earlier turn) replays from the
// start of what is kept.
func (d *Dir) ReadOut(seen int64, color bool) (Chunk, error) {
	f, err := os.OpenFile(d.OutPath(), os.O_RDONLY|noFollow, 0)
	if errors.Is(err, os.ErrNotExist) {
		return Chunk{Next: seen}, nil
	}
	if err != nil {
		return Chunk{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Chunk{}, err
	}
	if fi.Size() < int64(headerLen) {
		return Chunk{Next: seen}, nil // just created
	}
	var h [headerLen]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return Chunk{}, err
	}
	if string(h[:len(magic)]) != magic {
		return Chunk{}, fmt.Errorf("%s is not a turn output file", d.OutPath())
	}
	base := int64(binary.BigEndian.Uint64(h[len(magic):]))
	body := fi.Size() - int64(headerLen)
	end := base + body
	if seen > end {
		seen = base
	}
	c := Chunk{Next: end, Dropped: seen < base}
	if c.Dropped {
		notice := DropNotice + "\n"
		if color {
			notice = "\x1b[2m" + DropNotice + "\x1b[0m\n"
		}
		c.Data = []byte(notice)
		seen = base
	}
	rest := make([]byte, end-seen)
	if _, err := f.ReadAt(rest, int64(headerLen)+seen-base); err != nil && err != io.EOF {
		return Chunk{}, err
	}
	c.Data = append(c.Data, rest...)
	return c, nil
}
