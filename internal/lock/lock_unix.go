//go:build !windows

package lock

import (
	"errors"
	"os"
	"syscall"
)

func acquire(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }

// IsContended reports whether err from Acquire means another process holds the lock.
func IsContended(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
