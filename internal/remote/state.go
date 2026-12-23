package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

type fileRecord struct {
	RelPath       string `json:"rel_path,omitempty"`
	LocalHash     string `json:"local_hash,omitempty"`
	RemoteHash    string `json:"remote_hash,omitempty"`
	TakenHash     string `json:"taken_hash,omitempty"`
	Status        string `json:"status,omitempty"`
	LastWrittenAt int64  `json:"last_written_at,omitempty"`
}

type cacheRecord struct {
	LocalRel string `json:"local_rel,omitempty"`
	Hash     string `json:"hash,omitempty"`
	SyncedAt int64  `json:"synced_at,omitempty"`
	Pulled   bool   `json:"pulled,omitempty"`
}

type syncState struct {
	Initialized  bool                   `json:"initialized,omitempty"`
	New          fileRecord             `json:"new"`
	Pull         fileRecord             `json:"pull"`
	Tasks        map[string]fileRecord  `json:"tasks"`
	Index        map[string]string      `json:"index,omitempty"`
	Cache        map[string]cacheRecord `json:"cache,omitempty"`
	PluginHashes map[string]string      `json:"plugin_hashes,omitempty"`
}

// StatusSnapshot summarizes remote sync health for CLI status commands.
type StatusSnapshot struct {
	Enabled          bool   `json:"enabled"`
	Dir              string `json:"dir,omitempty"`
	SubmitMode       string `json:"submit_mode,omitempty"`
	NotifyConfigured bool   `json:"notify_configured"`
	DirExists        bool   `json:"dir_exists"`
	TrackedTasks     int    `json:"tracked_tasks"`
	CachedFiles      int    `json:"cached_files"`
	PulledFiles      int    `json:"pulled_files"`
	LastError        string `json:"last_error,omitempty"`
}

func statePath(p workspace.Paths) string {
	return filepath.Join(p.State(), "remote-sync.json")
}

func loadState(p workspace.Paths) (syncState, error) {
	st, _, err := loadStateWithRaw(p)
	return st, err
}

func loadStateWithRaw(p workspace.Paths) (syncState, []byte, error) {
	st := syncState{
		Tasks:        map[string]fileRecord{},
		Index:        map[string]string{},
		Cache:        map[string]cacheRecord{},
		PluginHashes: map[string]string{},
	}
	raw, err := os.ReadFile(statePath(p))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil, nil
	}
	if err != nil {
		return st, nil, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, nil, fmt.Errorf("remote state: %w", err)
	}
	if st.Tasks == nil {
		st.Tasks = map[string]fileRecord{}
	}
	if st.Index == nil {
		st.Index = map[string]string{}
	}
	if st.Cache == nil {
		st.Cache = map[string]cacheRecord{}
	}
	if st.PluginHashes == nil {
		st.PluginHashes = map[string]string{}
	}
	return st, raw, nil
}

func saveStateIfChanged(p workspace.Paths, st syncState, prevRaw []byte) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if prevRaw != nil && bytes.Equal(prevRaw, raw) {
		return nil
	}
	if err := os.MkdirAll(p.State(), 0700); err != nil {
		return err
	}
	return workspace.AtomicWrite(statePath(p), raw, 0600)
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:12])
}

func hashString(s string) string {
	return hashBytes([]byte(s))
}

func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func validateRemoteDirBounds(workspaceRoot, remoteDir string) error {
	wsAbs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return err
	}
	rmAbs, err := filepath.Abs(remoteDir)
	if err != nil {
		return err
	}
	if wsResolved, err := filepath.EvalSymlinks(wsAbs); err == nil {
		wsAbs = wsResolved
	}
	if rmResolved, err := filepath.EvalSymlinks(rmAbs); err == nil {
		rmAbs = rmResolved
	}
	if rmAbs == wsAbs {
		return fmt.Errorf("remote dir cannot be the same as workspace root")
	}
	if isSubPath(wsAbs, rmAbs) || isSubPath(rmAbs, wsAbs) {
		return fmt.Errorf("remote dir cannot overlap workspace root")
	}
	return nil
}

func isSubPath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

var (
	icloudConflictRE    = regexp.MustCompile(`^(.+?) \d+\.md$`)
	syncthingConflictRE = regexp.MustCompile(`^(.+?)\.sync-conflict-[^/]+\.md$`)
	cloudCopyConflictRE = regexp.MustCompile(`(?i)^(.+?) \([^)]*conflict[^)]*\)\.md$`)
)

// conflictBaseStem returns the canonical stem (without .md) when name matches
// common iCloud, Syncthing, Dropbox, or OneDrive conflict copy patterns.
func conflictBaseStem(name string) (string, bool) {
	for _, re := range []*regexp.Regexp{syncthingConflictRE, cloudCopyConflictRE, icloudConflictRE} {
		if m := re.FindStringSubmatch(name); len(m) == 2 && m[1] != "" {
			return m[1], true
		}
	}
	return "", false
}

// readRemoteFile reads a file from the cloud sync folder. On macOS iCloud Drive,
// a freshly synced dataless stub can transiently return EDEADLK; in that case
// we trigger a best-effort background download and report ready=false.
func readRemoteFile(path string) (data []byte, ready bool, err error) {
	data, err = os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if errors.Is(err, syscall.EDEADLK) {
		triggerCloudDownload(path)
		return nil, false, nil
	}
	return nil, false, err
}

func triggerCloudDownload(path string) {
	if runtime.GOOS != "darwin" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "brctl", "download", path).Run()
}
