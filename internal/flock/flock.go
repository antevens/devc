// Package flock serialises devc processes with exclusive file locks.
package flock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrLocked is returned by TryLock when another process holds the lock.
var ErrLocked = errors.New("held by another process")

// Lock takes an exclusive lock on the file at path, creating it and its
// directory, and waits until the lock is free. The returned function
// releases it.
func Lock(path string) (func(), error) {
	return lock(path, true)
}

// TryLock takes the lock Lock takes, but fails with ErrLocked instead of
// waiting when another process holds it.
func TryLock(path string) (func(), error) {
	return lock(path, false)
}

func lock(path string, wait bool) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f, wait); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { f.Close() }, nil
}
