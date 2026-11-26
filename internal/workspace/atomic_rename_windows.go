//go:build windows

package workspace

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	winErrAccessDenied     = syscall.Errno(5)
	winErrSharingViolation = syscall.Errno(32)
)

func atomicRename(from, to string) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		err = os.Rename(from, to)
		if err == nil {
			return nil
		}
		if !errors.Is(err, winErrAccessDenied) && !errors.Is(err, winErrSharingViolation) {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 20 * time.Millisecond)
	}
	return err
}
