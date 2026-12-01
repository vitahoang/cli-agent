//go:build windows

package session

import (
	"context"
	"time"
)

// TODO(M2): implement with LockFileEx before Windows ask ships
//
// Lock is a no-op stub on Windows for M1 (LockFileEx is future work).
func (s *Store) Lock(ctx context.Context, key string, timeout time.Duration) (func(), error) {
	return func() {}, nil
}
