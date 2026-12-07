//go:build !unix

package cli

// turnSupported: background turns do not exist on Windows.
var turnSupported = false

// runAskGuarded is never reached: turnSupported is false, so runAsk runs the
// ask as it is and checkTurnFlags refuses --turn-dir.
func runAskGuarded(Env, []string, string) int { return exitUsage }
