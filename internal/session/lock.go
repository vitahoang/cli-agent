package session

import (
	"errors"
	"time"
)

// ErrBusy means another process holds the conversation lock.
var ErrBusy = errors.New("conversation busy in another shell")

// DefaultLockTimeout is how long an ask waits for the lock (spec §7a-7).
const DefaultLockTimeout = 2 * time.Second

const lockPoll = 20 * time.Millisecond
