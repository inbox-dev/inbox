package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ViewProjector publishes navigation links for stable task data.
type ViewProjector interface {
	Sync(Paths) error
}

type PortableViewProjector struct{}

func (PortableViewProjector) Sync(p Paths) error { return syncPortableViews(p) }

// SyncViews mirrors receipt status into navigation links. Task files stay put.
// Windows uses the editor tree because ordinary symlinks may require privileges.
func SyncViews(p Paths, _ ...bool) error {
	return (PortableViewProjector{}).Sync(p)
}

func syncPortableViews(p Paths) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	tasks, err := List(p)
	if err != nil {
		return err
	}
	wanted := map[string]string{}
	names := map[string]int{}
	for _, task := range tasks {
		name := task.ID
		if SafeID(task.Meta.Title) {
			name = task.Meta.Title
		}
		names[name]++
	}
	for _, task := range tasks {
		var group string
		switch task.Status {
		case "needs-you", "your-todo":
			group = "needs-you"
			if task.Meta.Fault != "" {
				group = "errors"
			}
		case "review":
			group = "done"
		case "running":
			group = "running"
		case "later":
			group = "later"
		default:
			continue
		}
		name := task.ID
		if SafeID(task.Meta.Title) {
			name = task.Meta.Title
		}
		if names[name] > 1 {
			name += "-" + task.ID
		}
		view := filepath.Join(p.Root, group, name+".md")
		receipt := filepath.Join(task.Path, "receipt.md")
		wanted[view], err = filepath.Rel(filepath.Dir(view), receipt)
		if err != nil {
			return err
		}
	}
	for _, group := range []string{"errors", "needs-you", filepath.Join("needs-you", "done"), "done", "running", "later"} {
		dir := filepath.Join(p.Root, group)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(dir, 0700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("navigation path %s is not an owned directory", dir)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if _, ok := wanted[path]; ok {
				continue
			}
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			info, err := os.Lstat(path)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				continue
			}
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			resolved := filepath.Clean(filepath.Join(dir, target))
			rel, err := filepath.Rel(filepath.Join(p.Root, "tasks"), resolved)
			parts := strings.Split(rel, string(filepath.Separator))
			if err == nil && len(parts) == 2 && SafeID(parts[0]) && parts[1] == "receipt.md" {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	var errs []error
	paths := make([]string, 0, len(wanted))
	for path := range wanted {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		target := wanted[path]
		info, err := os.Lstat(path)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				old, err := os.Readlink(path)
				if err == nil && old == target {
					continue
				}
			}
			errs = append(errs, fmt.Errorf("navigation path %s already exists; preserved", path))
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := os.Symlink(target, path); err != nil {
			errs = append(errs, err)
		}
	}
	artifacts := filepath.Join(p.Root, "artifacts")
	if _, err := os.Lstat(artifacts); errors.Is(err, os.ErrNotExist) {
		if err := os.Symlink(filepath.Join("library", "artifacts"), artifacts); err != nil {
			errs = append(errs, err)
		}
	} else if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
