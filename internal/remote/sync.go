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
// and ingests edits, replies, and opt-in pull requests back.
func Sync(ctx context.Context, p workspace.Paths, cfg settings.Config) error {
	return SyncWithTasks(ctx, p, cfg, nil)
}

// SyncWithTasks behaves like Sync while reusing a pre-loaded workspace task
// snapshot when tasks is non-nil.
func SyncWithTasks(ctx context.Context, p workspace.Paths, cfg settings.Config, tasks []workspace.Task) error {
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
	st, prevRaw, err := loadStateWithRaw(p)
	if err != nil {
		return err
	}
	now := nowFunc().Unix()
	var errs []error
	if err := syncNewDoc(p, remoteDir, cfg, &st, now); err != nil {
		errs = append(errs, err)
	}
	if err := syncPullDoc(p, remoteDir, cfg, &st, now); err != nil {
		errs = append(errs, err)
	}
	activeCache := map[string]bool{}
	if err := syncActiveTasks(p, remoteDir, cfg, &st, activeCache, now, tasks); err != nil {
		errs = append(errs, err)
	}
	cleanupRetiredIndexMirrors(remoteDir, &st)
	cleanupRetiredRootExtras(remoteDir, &st)
	syncObsidianPlugin(p, remoteDir, &st)
	evictStaleCache(remoteDir, cfg, &st, activeCache, now)
	hideEmptyLaterDir(remoteDir, cfg.ViewStyle)
	st.Initialized = true
	if err := saveStateIfChanged(p, st, prevRaw); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Status reports current remote sync configuration and state for CLI display.
func Status(p workspace.Paths, cfg settings.Config) StatusSnapshot {
	snap := StatusSnapshot{
		Enabled:          cfg.Remote.Enabled,
		SubmitMode:       cfg.Remote.EffectiveSubmitMode(),
		NotifyConfigured: strings.TrimSpace(cfg.Remote.NotifyURL) != "",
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
	for _, sub := range []string{"", views.Action, views.Doing, views.Done} {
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

func cleanupRetiredRootExtras(remoteDir string, st *syncState) {
	dropDir := filepath.Join(remoteDir, "new")
	if entries, err := os.ReadDir(dropDir); err == nil && len(entries) == 0 {
		_ = os.Remove(dropDir)
	}
	if st.Pull.RemoteHash != "" && st.Pull.TakenHash == "" {
		if removeIfUnmodified(filepath.Join(remoteDir, "pull.md"), st.Pull.RemoteHash, remoteDir) {
			st.Pull = fileRecord{}
		}
	}
}

func hideEmptyLaterDir(remoteDir, viewStyle string) {
	laterDir := filepath.Join(remoteDir, workspace.ViewsForStyle(viewStyle).Later)
	entries, err := os.ReadDir(laterDir)
	if err == nil && len(entries) == 0 {
		_ = os.Remove(laterDir)
	}
}

func syncNewDoc(p workspace.Paths, remoteDir string, cfg settings.Config, st *syncState, now int64) error {
	mode := cfg.Remote.EffectiveSubmitMode()
	newPath := filepath.Join(remoteDir, "new.md")
	desired := appendNewControls(string(templates.ComposeForConfig(cfg)), mode)
	desiredHash := hashString(desired)

	raw, ready, err := readRemoteFile(newPath)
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
	if !ready {
		return nil
	}
	curHash := hashBytes(raw)
	if curHash != st.New.RemoteHash && curHash != st.New.TakenHash {
		return handleNewEdit(p, remoteDir, newPath, string(raw), curHash, cfg, st, now)
	}
	if curHash == st.New.RemoteHash && desiredHash != st.New.LocalHash {
		if err := workspace.AtomicWrite(newPath, []byte(desired), 0600); err != nil {
			return err
		}
		st.New = fileRecord{RelPath: "new.md", LocalHash: desiredHash, RemoteHash: desiredHash, LastWrittenAt: now}
	}
	return nil
}

func handleNewEdit(p workspace.Paths, remoteDir, newPath, raw, curHash string, cfg settings.Config, st *syncState, now int64) error {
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
	// Use the canonical request-<12hex>.md prefix so runner auto-names and classifies the task.
	qName := fmt.Sprintf("request-%s.md", hashString(rewritten)[:12])
	if err := workspace.AtomicWrite(filepath.Join(p.Queue(), qName), []byte(rewritten), 0600); err != nil {
		return err
	}
	baseTemplate := string(templates.ComposeForConfig(cfg))
	baseHash := hashString(appendNewControls(baseTemplate, mode))
	ts := time.Unix(now, 0).Local().Format("15:04:05")
	ack := formatAckBanner(cfg.Language, "new task", rewritten, ts)
	nextDoc := appendNewControlsWithAck(baseTemplate, mode, ack)
	if err := workspace.AtomicWrite(newPath, []byte(nextDoc), 0600); err != nil {
		return err
	}
	st.New = fileRecord{RelPath: "new.md", LocalHash: baseHash, RemoteHash: hashString(nextDoc), TakenHash: curHash, LastWrittenAt: now}
	notifyPushAsync(cfg, pushAckPayload(cfg.Language, remoteDir, "new.md", "", "new", rewritten))
	slog.Info("remote new task", "queued", qName)
	return nil
}
