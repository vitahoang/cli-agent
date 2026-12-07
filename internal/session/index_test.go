package session

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestIndexCapAndOrder(t *testing.T) {
	s := New(t.TempDir())
	for i := 0; i < 25; i++ {
		if err := s.IndexAdd("claude", Entry{ID: fmt.Sprint("id", i), Key: "k", Started: time.Unix(int64(i), 0), First: "m"}); err != nil {
			t.Fatal(err)
		}
	}
	es, _ := s.IndexList("claude")
	if len(es) != IndexMax || es[0].ID != "id24" || es[19].ID != "id5" {
		t.Fatalf("len=%d first=%v last=%v", len(es), es[0].ID, es[len(es)-1].ID)
	}
	if other, _ := s.IndexList("codex"); len(other) != 0 {
		t.Fatalf("other backend: %v", other)
	}
}

func TestIndexKnownIDUntouchedAndMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	s := New(t.TempDir())
	s.IndexAdd("claude", Entry{ID: "a", First: "one"})
	s.IndexAdd("claude", Entry{ID: "b", First: "two"})
	s.IndexAdd("claude", Entry{ID: "a", First: "changed"})
	es, _ := s.IndexList("claude")
	if len(es) != 2 || es[0].ID != "b" || es[1].First != "one" {
		t.Fatalf("%v", es)
	}
	fi, err := os.Stat(s.indexPath("claude"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
}
