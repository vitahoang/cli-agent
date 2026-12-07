//go:build !windows

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureRefusesLooseSocketDir(t *testing.T) {
	base := shortDir(t)
	dir := filepath.Join(base, "d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	spawned := false
	err := Ensure(context.Background(), filepath.Join(dir, "daemon.sock"), func() error { spawned = true; return nil })
	if !errors.Is(err, ErrUnsafeSocketDir) || spawned {
		t.Fatalf("err = %v, spawned = %v; want ErrUnsafeSocketDir and no spawn", err, spawned)
	}
	if _, err := os.Lstat(filepath.Join(dir, "spawn.lock")); err == nil {
		t.Error("spawn.lock created in an unsafe folder")
	}
	if _, err := Dial(filepath.Join(dir, "daemon.sock")); !errors.Is(err, ErrUnsafeSocketDir) {
		t.Errorf("Dial err = %v, want ErrUnsafeSocketDir", err)
	}
}

func TestEnsureRefusesSymlinkedSocketDir(t *testing.T) {
	base := shortDir(t)
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	err := Ensure(context.Background(), filepath.Join(link, "daemon.sock"), func() error { return nil })
	if !errors.Is(err, ErrUnsafeSocketDir) {
		t.Fatalf("err = %v, want ErrUnsafeSocketDir", err)
	}
}

func TestDialRefusesPeerUIDMismatch(t *testing.T) {
	sock := filepath.Join(shortDir(t), "p", "daemon.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	c, err := Dial(sock)
	if err != nil {
		t.Fatalf("matching peer refused: %v", err)
	}
	c.Close()
	old := peerUIDFunc
	t.Cleanup(func() { peerUIDFunc = old })
	peerUIDFunc = func(net.Conn) (int, error) { return os.Getuid() + 1, nil }
	if _, err := Dial(sock); !errors.Is(err, ErrUnsafePeer) {
		t.Fatalf("err = %v, want ErrUnsafePeer", err)
	}
}
