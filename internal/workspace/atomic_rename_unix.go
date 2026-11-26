//go:build !windows

package workspace

import "os"

func atomicRename(from, to string) error {
	return os.Rename(from, to)
}
