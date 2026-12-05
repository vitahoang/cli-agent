package daemon

import (
	"context"
	"fmt"
)

// ProbeResult is what a daemon says about itself.
type ProbeResult struct {
	Version   int   // the protocol version the daemon speaks
	Processes int   // warm processes it holds (0 if it refused our version)
	Build     Build // zero when the daemon does not report one (older daemons)
	Draining  bool  // it is draining for an upgrade
	// ReportsBuild: status carried a build (daemons before the upgrade op
	// send none).
	ReportsBuild bool
}

// Stale reports whether a client built as me should replace this daemon
// (same protocol): one that reports no build at all predates the upgrade
// op and is older; otherwise NeedsUpgrade decides.
func (p ProbeResult) Stale(me Build) bool {
	if !p.ReportsBuild {
		return true
	}
	return NeedsUpgrade(me, p.Build)
}

// Probe asks a running daemon for its protocol version and build. It never
// starts a daemon: with none running the error wraps ErrConnection.
func (c Client) Probe() (ProbeResult, error) { return c.ProbeContext(context.Background()) }

// ProbeContext is Probe; ctx can shorten the usual control-request timeout.
func (c Client) ProbeContext(ctx context.Context) (ProbeResult, error) {
	var st StatusReply
	end, err := c.simple(ctx, Request{V: Version, Op: OpStatus}, func(f Frame) error {
		if f.Status != nil {
			st = *f.Status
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
	r := ProbeResult{Version: Version, Processes: len(st.Processes), Draining: st.Draining}
	if st.Build != nil {
		r.Build, r.ReportsBuild = *st.Build, true
	}
	return r, nil
}
