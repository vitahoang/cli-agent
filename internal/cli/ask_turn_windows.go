//go:build windows

package cli

// turnSupported: background turns do not exist on Windows.
var turnSupported = false

// runAskToFile is never reached: checkTurnFlags refuses --turn-dir.
func runAskToFile(Env, askOpts) int { return exitUsage }
