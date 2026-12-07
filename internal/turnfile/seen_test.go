package turnfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeenRoundTrip(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "turn"))
	if err != nil {
		t.Fatal(err)
	}
	if off, id := d.Seen(); off != 0 || id != 0 {
		t.Fatalf("Seen() with no file = %d,%d, want 0,0", off, id)
	}
	if err := d.SaveSeen(1234, 99); err != nil {
		t.Fatal(err)
	}
	if off, id := d.Seen(); off != 1234 || id != 99 {
		t.Fatalf("Seen() = %d,%d, want 1234,99", off, id)
	}
	skipWindowsModes(t)
	if m := mode(t, filepath.Join(d.Path(), "seen")); m != 0o600 {
		t.Errorf("seen mode %v, want 0600", m)
	}
	// garbage reads as 0
	if err := os.WriteFile(filepath.Join(d.Path(), "seen"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if off, id := d.Seen(); off != 0 || id != 0 {
		t.Errorf("Seen() of garbage = %d,%d, want 0,0", off, id)
	}
}
