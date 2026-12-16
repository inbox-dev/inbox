package remote

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var nowFunc = time.Now

// Sync mirrors active workspace tasks into the user's configured sync directory
// and ingests edits, replies, drop-box requests, and on-demand pull requests back.
func Sync(ctx context.Context, p workspace.Paths, cfg settings.Config) error {
	if !cfg.Remote.Enabled {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	remoteDir, err := cfg.Remote.ResolvedDir()
	if err != nil {
		return err
	}
	if remoteDir == "" {
		return errors.New("remote sync enabled without dir")
	}
	if err := validateRemoteDirBounds(p.Root, remoteDir); err != nil {
		return err
	}
	if err := ensureRemoteDirs(remoteDir, cfg.ViewStyle); err != nil {
		return err
	}
	st, err := loadState(p)
	if err != nil {
		return err
	}
	now := nowFunc().Unix()
	var errs []error
	if err := syncDropBox(p, remoteDir, cfg, now); err != nil {
		errs = append(errs, err)
	}
	if err := syncNewDoc(p, remoteDir, cfg, &st, now); err != nil {
		errs = append(errs, err)
	}
	if err := syncPullDoc(p, remoteDir, cfg, &st, now); err != nil {
		errs = append(errs, err)
	}
	activeCache := map[string]bool{}
	if err := syncActiveTasks(p, remoteDir, cfg, &st, activeCache, now); err != nil {
		errs = append(errs, err)
	}
	syncProjectIndexes(p, remoteDir, &st)
	evictExpiredCache(remoteDir, cfg, &st, activeCache, now)
	hideEmptyLaterDir(remoteDir, cfg.ViewStyle)
	if err := saveState(p, st); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Status reports current remote sync configuration and state for CLI display.
func Status(p workspace.Paths, cfg settings.Config) StatusSnapshot {
	snap := StatusSnapshot{
		Enabled:    cfg.Remote.Enabled,
		SubmitMode: cfg.Remote.EffectiveSubmitMode(),
	}
	if dir, err := cfg.Remote.ResolvedDir(); err == nil {
		snap.Dir = dir
		if dir != "" {
			if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
				snap.DirExists = true
			}
		}
	}
	if st, err := loadState(p); err == nil {
		snap.TrackedTasks = len(st.Tasks)
		snap.CachedFiles = len(st.Cache)
		for _, rec := range st.Cache {
			if rec.Pulled {
				snap.PulledFiles++
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(p.State(), "remote-error.txt")); err == nil {
		snap.LastError = strings.TrimSpace(string(raw))
	}
	return snap
}

func ensureRemoteDirs(remoteDir, viewStyle string) error {
	views := workspace.ViewsForStyle(viewStyle)
	for _, sub := range []string{"", "new", views.Action, views.Doing, views.Done} {
		dir := remoteDir
		if sub != "" {
			dir = filepath.Join(remoteDir, sub)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	return nil
}

func hideEmptyLaterDir(remoteDir, viewStyle string) {
	laterDir := filepath.Join(remoteDir, workspace.ViewsForStyle(viewStyle).Later)
	entries, err := os.ReadDir(laterDir)
	if err == nil && len(entries) == 0 {
		_ = os.Remove(laterDir)
	}
}

func syncDropBox(p workspace.Paths, remoteDir string, cfg settings.Config, now int64) error {
	dropDir := filepath.Join(remoteDir, "new")
	entries, err := os.ReadDir(dropDir)
	if err != nil {
		return err
	}
	quietSec := min(cfg.Remote.EffectiveQuietSeconds(), 2)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(dropDir, entry.Name())
		if !isQuietFile(path, quietSec, now) {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(raw)) == "" {
			continue
		}
		rewritten, err := copyRemoteImages(remoteDir, path, filepath.Join(p.Queue(), ".attachments"), ".inbox/queue/.attachments/", string(raw))
		if err != nil {
			return err
		}
		qName := fmt.Sprintf("remote-drop-%s.md", hashString(entry.Name() + "\n" + rewritten)[:12])
		if err := workspace.AtomicWrite(filepath.Join(p.Queue(), qName), []byte(strings.TrimRight(rewritten, "\n")+"\n"), 0600); err != nil {
			return err
		}
		_ = os.Remove(path)
		slog.Info("remote drop-box intake", "file", entry.Name(), "queued", qName)
	}
	return nil
}

func syncNewDoc(p workspace.Paths, remoteDir string, cfg settings.Config, st *syncState, now int64) error {
	mode := cfg.Remote.EffectiveSubmitMode()
	newPath := filepath.Join(remoteDir, "new.md")
	desired := appendNewControls(string(templates.ComposeForConfig(cfg)), mode)
	desiredHash := hashString(desired)

	raw, err := os.ReadFile(newPath)
	if errors.Is(err, os.ErrNotExist) {
		if writeErr := workspace.AtomicWrite(newPath, []byte(desired), 0600); writeErr != nil {
			return writeErr
		}
		st.New = fileRecord{RelPath: "new.md", LocalHash: desiredHash, RemoteHash: desiredHash, LastWrittenAt: now}
		return nil
	}
	if err != nil {
		return err
	}
	curHash := hashBytes(raw)
	if curHash != st.New.RemoteHash && curHash != st.New.TakenHash {
		return handleNewEdit(p, remoteDir, newPath, string(raw), curHash, desired, desiredHash, cfg, st, now)
	}
	if curHash == st.New.RemoteHash && desiredHash != st.New.RemoteHash {
		if err := workspace.AtomicWrite(newPath, []byte(desired), 0600); err != nil {
			return err
		}
		st.New = fileRecord{RelPath: "new.md", LocalHash: desiredHash, RemoteHash: desiredHash, LastWrittenAt: now}
	}
	return nil
}

func handleNewEdit(p workspace.Paths, remoteDir, newPath, raw, curHash, desired, desiredHash string, cfg settings.Config, st *syncState, now int64) error {
	mode := cfg.Remote.EffectiveSubmitMode()
	if mode != "checkbox" && !isQuietFile(newPath, cfg.Remote.EffectiveQuietSeconds(), now) {
		return nil
	}
	content, ok := parseNewDocument(raw, mode)
	if !ok {
		return nil
	}
	rewritten, err := copyRemoteImages(remoteDir, newPath, filepath.Join(p.Queue(), ".attachments"), ".inbox/queue/.attachments/", content)
	if err != nil {
		return err
	}
	qName := fmt.Sprintf("remote-new-%s.md", hashString(rewritten)[:12])
	if err := workspace.AtomicWrite(filepath.Join(p.Queue(), qName), []byte(rewritten), 0600); err != nil {
		return err
	}
	if err := workspace.AtomicWrite(newPath, []byte(desired), 0600); err != nil {
		return err
	}
	st.New = fileRecord{RelPath: "new.md", LocalHash: desiredHash, RemoteHash: desiredHash, TakenHash: curHash, LastWrittenAt: now}
	slog.Info("remote new task", "queued", qName)
	return nil
}
