package daemon

import (
	"context"
	"fmt"
)

// ProbeResult is what a daemon says about itself.
type ProbeResult struct {
	Version   int // the protocol version the daemon speaks
	Processes int // warm processes it holds (0 if it refused our version)
}

// Probe asks a running daemon for its protocol version. It never starts a
// daemon: with none running the error wraps ErrConnection.
func (c Client) Probe() (ProbeResult, error) {
	var procs []ProcInfo
	end, err := c.simple(context.Background(), Request{V: Version, Op: OpStatus}, func(f Frame) error {
		if f.Status != nil {
			procs = f.Status.Processes
		}
		return nil
	})
	if err != nil {
		return ProbeResult{}, err
	}
	if end.Reason == ReasonVersion {
		return ProbeResult{Version: end.V}, nil
	}
	if !end.OK {
		return ProbeResult{}, fmt.Errorf("daemon: status refused: %s", end.Reason)
	}
	return ProbeResult{Version: Version, Processes: len(procs)}, nil
}
