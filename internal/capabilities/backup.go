package capabilities

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func readJSON(path string, out any) error {
	raw, err := readRegular(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: invalid JSON: %w", path, err)
	}
	return nil
}

func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: expected regular file", path)
	}
	return os.ReadFile(path)
}

func unchanged(path string, old []byte) error {
	raw, err := readRegular(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, old) {
		return fmt.Errorf("%s changed during sync", path)
	}
	return nil
}

func backupAndReplace(p workspace.Paths, c fileChange) error {
	if err := unchanged(c.path, c.old); err != nil {
		return err
	}
	if bytes.Equal(c.old, c.next) {
		return nil
	}
	// Native files may include credentials unrelated to Inbox. Their complete
	// backups stay beside the executor's private config, outside the workspace.
	if c.old != nil && !within(filepath.Join(p.Root, ".state"), c.path) {
		dir := filepath.Dir(nativeBackupPath(c.path, c.old))
		if info, err := os.Lstat(dir); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("native backup directory is not a private directory")
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0700); err != nil {
			return err
		}
		bpath := nativeBackupPath(c.path, c.old)
		f, err := os.OpenFile(bpath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			existing, readErr := readRegular(bpath)
			if readErr != nil || !bytes.Equal(existing, c.old) {
				return fmt.Errorf("native backup path conflict")
			}
		} else if err != nil {
			return err
		} else {
			if _, err = f.Write(c.old); err != nil {
				f.Close()
				os.Remove(bpath)
				return err
			}
			if err = f.Sync(); err != nil {
				f.Close()
				os.Remove(bpath)
				return err
			}
			if err = f.Close(); err != nil {
				return err
			}
		}
	}
	return workspace.AtomicWrite(c.path, c.next, 0600)
}

func nativeBackupPath(path string, old []byte) string {
	sum := sha256.Sum256(old)
	return filepath.Join(filepath.Dir(path), ".inbox-backups", fmt.Sprintf("%s.%x.bak", filepath.Base(path), sum[:6]))
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
