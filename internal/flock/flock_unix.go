//go:build linux || darwin || dragonfly || freebsd || illumos || netbsd || openbsd

package flock

import (
	"os"
	"syscall"
)

// lockFile takes an exclusive lock on f, waiting until it is free, or
// failing with ErrLocked when it is not and wait is false. Closing f
// releases it.
func lockFile(f *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	for {
		switch err := syscall.Flock(int(f.Fd()), how); err {
		case syscall.EINTR:
		case syscall.EWOULDBLOCK:
			return ErrLocked
		default:
			return err
		}
	}
}
