//go:build !(linux || darwin || dragonfly || freebsd || illumos || netbsd || openbsd)

package flock

import "os"

// lockFile does nothing on systems without flock, where every lock is
// taken at once.
func lockFile(*os.File, bool) error {
	return nil
}
