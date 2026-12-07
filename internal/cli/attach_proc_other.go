//go:build darwin || freebsd || netbsd || openbsd

package cli

// pidStartMatches: no cheap, portable process start time here, so a reused
// pid cannot be told from the turn; the plain kill(pid, 0) check stands.
func pidStartMatches(int, int64) bool { return true }
