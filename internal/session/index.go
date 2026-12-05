package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// IndexMax is how many conversations the index keeps per backend.
const IndexMax = 20

// Entry is one remembered conversation.
type Entry struct {
	ID      string    `json:"id"`
	Key     string    `json:"key"` // the scope key it was started under
	Started time.Time `json:"started"`
	First   string    `json:"first"` // first message: sanitized, redacted, one line
}

func (s *Store) indexPath(backend string) string {
	return filepath.Join(s.Dir, "index-"+backend+".json")
}

// IndexList returns backend's entries, newest first. A missing or corrupt
// index is an empty one.
func (s *Store) IndexList(backend string) ([]Entry, error) {
	b, err := os.ReadFile(s.indexPath(backend))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var es []Entry
	if json.Unmarshal(b, &es) != nil {
		return nil, nil
	}
	return es, nil
}

// IndexAdd puts e at the front of backend's index unless an entry with its
// id exists (later turns update nothing), keeping the newest IndexMax. The
// file is written atomically, mode 0600.
func (s *Store) IndexAdd(backend string, e Entry) error {
	unlock, err := s.Lock(context.Background(), "index-"+backend, 2*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	es, err := s.IndexList(backend)
	if err != nil {
		return err
	}
	for _, x := range es {
		if x.ID == e.ID {
			return nil
		}
	}
	es = append([]Entry{e}, es...)
	if len(es) > IndexMax {
		es = es[:IndexMax]
	}
	b, err := json.Marshal(es)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.indexPath(backend))
}
