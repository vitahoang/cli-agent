package session

import "testing"

// The main session's key is fixed per backend and can never be a folder's.
func TestMainKey(t *testing.T) {
	if k := MainKey("claude"); k != "main-claude" {
		t.Fatalf("MainKey = %q", k)
	}
	if MainKey("claude") == Key("main", "claude") || MainKey("claude") == MainKey("codex") {
		t.Fatal("keys collide")
	}
}
