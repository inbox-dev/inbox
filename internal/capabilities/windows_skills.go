package capabilities

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Windows does not require developer-mode symlinks: selected Skills are
// published as guarded directory copies to Codex's native skill catalog.
func checkWindowsSkills(base, root string, selected []string, previous map[string]string) error {
	names := map[string]bool{}
	for _, n := range selected {
		names[n] = true
	}
	for n := range previous {
		names[n] = true
	}
	for name := range names {
		target := filepath.Join(base, name)
		if names[name] && contains(selected, name) {
			if err := portableSkill(filepath.Join(root, name)); err != nil {
				return fmt.Errorf("skill %q: %w", name, err)
			}
		}
		info, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) {
			if previous[name] != "" {
				return fmt.Errorf("managed skill %q is missing", name)
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("skill %q native path conflicts", name)
		}
		expected := previous[name]
		if expected == "" {
			return fmt.Errorf("skill %q native directory is unowned", name)
		}
		got, e := skillDigest(target)
		if e != nil || fmt.Sprintf("%x", got) != expected {
			return fmt.Errorf("skill %q native copy changed since last sync", name)
		}
	}
	return nil
}
func portableSkill(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link %s requires conversion before Windows publication", path)
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("unsupported skill file %s", path)
		}
		return nil
	})
}
func publishWindowsSkills(base, root string, selected []string, previous map[string]string) error {
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, n := range selected {
		names[n] = true
	}
	for n := range previous {
		names[n] = true
	}
	for name := range names {
		target := filepath.Join(base, name)
		_, err := os.Lstat(target)
		exists := err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if exists {
			got, e := skillDigest(target)
			if e != nil || fmt.Sprintf("%x", got) != previous[name] {
				return fmt.Errorf("skill %q native copy changed during sync", name)
			}
		}
		chosen := contains(selected, name)
		if !chosen {
			if exists {
				if err := backupSkill(target, name, previous[name]); err != nil {
					return err
				}
				if err := os.RemoveAll(target); err != nil {
					return err
				}
			}
			continue
		}
		src := filepath.Join(root, name)
		want, e := skillDigest(src)
		if e != nil {
			return e
		}
		if exists && fmt.Sprintf("%x", want) == previous[name] {
			continue
		}
		fresh, e := os.MkdirTemp(base, ".inbox-skill-")
		if e != nil {
			return e
		}
		if e = copySkillTree(src, fresh); e != nil {
			_ = os.RemoveAll(fresh)
			return e
		}
		if !exists {
			if e = os.Rename(fresh, target); e != nil {
				_ = os.RemoveAll(fresh)
				return e
			}
			continue
		}
		if e = backupSkill(target, name, previous[name]); e != nil {
			_ = os.RemoveAll(fresh)
			return e
		}
		old, e := os.MkdirTemp(base, ".inbox-old-")
		if e != nil {
			_ = os.RemoveAll(fresh)
			return e
		}
		_ = os.Remove(old)
		if e = os.Rename(target, old); e != nil {
			_ = os.RemoveAll(fresh)
			return e
		}
		if e = os.Rename(fresh, target); e != nil {
			_ = os.Rename(old, target)
			_ = os.RemoveAll(fresh)
			return e
		}
		if e = os.RemoveAll(old); e != nil {
			return e
		}
	}
	return nil
}
func backupSkill(path, name, hash string) error {
	if hash == "" || strings.ContainsAny(name, "/\\") {
		return errors.New("invalid managed skill backup")
	}
	dir := filepath.Join(filepath.Dir(filepath.Dir(path)), ".inbox-backups", "skills")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	target := filepath.Join(dir, name+"."+hash[:12]+".bak")
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Mkdir(target, 0700); err != nil {
		return err
	}
	if err := copySkillTree(path, target); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return nil
}
func copySkillTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(src, path)
		if e != nil {
			return e
		}
		target := filepath.Join(dst, rel)
		info, e := d.Info()
		if e != nil {
			return e
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular skill file %s", path)
		}
		in, e := os.Open(path)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if e != nil {
			return e
		}
		_, e = io.Copy(out, in)
		closeErr := out.Close()
		if e != nil {
			return e
		}
		return closeErr
	})
}
func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
