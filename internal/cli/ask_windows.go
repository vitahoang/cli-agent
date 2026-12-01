//go:build windows

package cli

// ignoreStopSignals: there is no job control on Windows.
func ignoreStopSignals() {}
