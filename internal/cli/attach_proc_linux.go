//go:build linux

package cli

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"time"
)

// startWindow is how far a process's start may be from the turn's recorded
// start (written by the turn a moment after it began) and still be it.
const startWindow = 10 // seconds

// pidStartMatches reports whether process pid began about when the turn
// started (Status.Started, Unix seconds), so a recycled pid is not taken for
// the turn. The start comes from /proc/<pid>/stat (field 22, in clock ticks
// since boot, taken as 100 per second) and /proc/uptime. When either cannot
// be read, or started is 0, it says yes: the plain kill(pid, 0) check stands.
func pidStartMatches(pid int, started int64) bool {
	if started <= 0 {
		return true
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// "pid (comm) state ppid ..." comm may hold spaces and parentheses
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return true
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 { // starttime is field 22: index 19 after comm
		return true
	}
	ticks, err := strconv.ParseInt(f[19], 10, 64)
	if err != nil {
		return true
	}
	u, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return true
	}
	uf := strings.Fields(string(u))
	if len(uf) == 0 {
		return true
	}
	up, err := strconv.ParseFloat(uf[0], 64)
	if err != nil {
		return true
	}
	age := up - float64(ticks)/100 // seconds since the process started
	start := time.Now().Unix() - int64(age)
	d := start - started
	if d < 0 {
		d = -d
	}
	return d <= startWindow
}
