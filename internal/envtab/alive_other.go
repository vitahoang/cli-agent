//go:build !unix

package envtab

// alive: no cheap check here; tab files are only written on unix.
var alive = func(int) bool { return true }
