package flock

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestTryLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dir", "test.lock")
	unlock, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("lock directory: %v, %v", info.Mode(), err)
	}
	if _, err := TryLock(path); !errors.Is(err, ErrLocked) {
		t.Errorf("second lock: %v, want ErrLocked", err)
	}

	locked := make(chan struct{})
	go func() {
		release, err := Lock(path)
		if err != nil {
			t.Error(err)
		} else {
			release()
		}
		close(locked)
	}()
	select {
	case <-locked:
		t.Fatal("Lock did not wait for the held lock")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-locked

	again, err := TryLock(path)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}

func TestTryLockOtherProcess(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock not installed")
	}
	path := filepath.Join(t.TempDir(), "test.lock")
	unlock, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("flock", "--nonblock", path, "true").Run(); err == nil {
		t.Error("another process took the held lock")
	}
	unlock()
	if err := exec.Command("flock", "--nonblock", path, "true").Run(); err != nil {
		t.Errorf("another process after the release: %v", err)
	}
}
