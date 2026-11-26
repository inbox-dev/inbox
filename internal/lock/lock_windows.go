//go:build windows

package lock

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

const errLockViolation = syscall.Errno(33)

func acquire(f *os.File) error {
	var overlapped syscall.Overlapped
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")
	result, _, err := proc.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if result == 0 {
		return err
	}
	return nil
}

// IsContended reports whether err from Acquire means another process holds the lock.
func IsContended(err error) bool {
	return errors.Is(err, errLockViolation)
}
