//go:build !windows

package session

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLockBusyThenRelease(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "sessions"))
	ctx := context.Background()
	unlock, err := s.Lock(ctx, "k", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = s.Lock(ctx, "k", 200*time.Millisecond)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	if el := time.Since(start); el < 150*time.Millisecond {
		t.Fatalf("returned too early: %v", el)
	}
	if _, err := s.Lock(ctx, "other", 200*time.Millisecond); err != nil {
		t.Fatalf("different key should not block: %v", err)
	}
	unlock()
	u2, err := s.Lock(ctx, "k", 200*time.Millisecond)
	if err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	u2()
}

func TestLockContextCancel(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "sessions"))
	unlock, _ := s.Lock(context.Background(), "k", time.Second)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := s.Lock(ctx, "k", 5*time.Second)
	if err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("want ctx error, got %v", err)
	}
}

// A zero timeout waits without limit: only ctx ends the wait.
func TestLockZeroTimeoutWaitsUntilCancelled(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "sessions"))
	unlock, _ := s.Lock(context.Background(), "k", time.Second)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := s.Lock(ctx, "k", 0)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want the ctx error, got %v", err)
	}
	if el := time.Since(start); el < 250*time.Millisecond {
		t.Fatalf("returned after %v", el)
	}
}
