package session

import (
	"errors"
	"time"
)

// ErrBusy means another process holds the conversation lock.
var ErrBusy = errors.New("conversation busy in another shell")

const lockPoll = 20 * time.Millisecond
