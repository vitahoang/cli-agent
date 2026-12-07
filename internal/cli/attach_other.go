//go:build !(linux || darwin || freebsd || netbsd || openbsd)

package cli

// registerAttach: `attach` does not exist on this platform (no pty, no
// background turns); the foreground ask is unchanged.
func registerAttach(*Root) {}
