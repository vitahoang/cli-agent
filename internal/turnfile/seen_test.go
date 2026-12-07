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
	if got := d.Seen(); got != 0 {
		t.Fatalf("Seen() with no file = %d, want 0", got)
	}
	if err := d.SaveSeen(1234); err != nil {
		t.Fatal(err)
	}
	if got := d.Seen(); got != 1234 {
		t.Fatalf("Seen() = %d, want 1234", got)
	}
	skipWindowsModes(t)
	if m := mode(t, filepath.Join(d.Path(), "seen")); m != 0o600 {
		t.Errorf("seen mode %v, want 0600", m)
	}
	// garbage reads as 0
	if err := os.WriteFile(filepath.Join(d.Path(), "seen"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := d.Seen(); got != 0 {
		t.Errorf("Seen() of garbage = %d, want 0", got)
	}
}
