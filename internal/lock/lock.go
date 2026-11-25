// Package lock holds a kernel-backed workspace lock released on process exit.
package lock

import (
	"fmt"
	"os"
	"path/filepath"
)

type Lock struct{ file *os.File }

func Acquire(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = acquire(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("workspace already running or lock unavailable: %w", err)
	}
	return &Lock{f}, nil
}
func (l *Lock) Close() error { return l.file.Close() }
