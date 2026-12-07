//go:build windows

package daemon

import "os"

// Windows has no unix-style owner or mode to check.
func verifyDir(string, os.FileInfo) error { return nil }
