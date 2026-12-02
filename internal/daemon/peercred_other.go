//go:build !linux && !darwin

package daemon

import (
	"errors"
	"net"
)

// peerUID is unsupported here, so every peer is rejected.
func peerUID(net.Conn) (int, error) {
	return -1, errors.New("daemon: peer credentials unsupported on this OS")
}
