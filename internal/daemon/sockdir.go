package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// ErrUnsafeSocketDir means the socket's folder is not a private folder of
// ours, so nothing is sent to a socket in it.
var ErrUnsafeSocketDir = errors.New("daemon: unsafe socket folder")

// ErrUnsafePeer means the process listening on the socket is not ours.
var ErrUnsafePeer = errors.New("daemon: socket peer is another user")

// peerUIDFunc finds the peer's uid (replaced in tests).
var peerUIDFunc = peerUID

// checkSocketDir requires the socket's folder, if it exists, to be a real
// folder (not a symlink) owned by us with mode 0700. A folder under /tmp
// can be pre-created by another user, who would then receive our prompts.
// A missing folder passes (nothing listens there; Ensure creates it and
// checks again with mustExist).
func checkSocketDir(socket string, mustExist bool) error {
	dir := filepath.Dir(socket)
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) && !mustExist {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafeSocketDir, err)
	}
	if err := verifyDir(dir, fi); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafeSocketDir, err)
	}
	return nil
}

// checkPeer refuses a connection whose listener is another user's.
func checkPeer(c net.Conn) error {
	uid, err := peerUIDFunc(c)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafePeer, err)
	}
	if uid != os.Getuid() {
		return fmt.Errorf("%w (uid %d)", ErrUnsafePeer, uid)
	}
	return nil
}
