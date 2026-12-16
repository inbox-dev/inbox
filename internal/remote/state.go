package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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
	New   fileRecord             `json:"new"`
	Pull  fileRecord             `json:"pull"`
	Tasks map[string]fileRecord  `json:"tasks"`
	Index map[string]string      `json:"index,omitempty"`
	Cache map[string]cacheRecord `json:"cache,omitempty"`
}

// StatusSnapshot summarizes remote sync health for CLI status commands.
type StatusSnapshot struct {
	Enabled      bool   `json:"enabled"`
	Dir          string `json:"dir,omitempty"`
	SubmitMode   string `json:"submit_mode,omitempty"`
	DirExists    bool   `json:"dir_exists"`
	TrackedTasks int    `json:"tracked_tasks"`
	CachedFiles  int    `json:"cached_files"`
	PulledFiles  int    `json:"pulled_files"`
	LastError    string `json:"last_error,omitempty"`
}

func statePath(p workspace.Paths) string {
	return filepath.Join(p.State(), "remote-sync.json")
}

func loadState(p workspace.Paths) (syncState, error) {
	st := syncState{
		Tasks: map[string]fileRecord{},
		Index: map[string]string{},
		Cache: map[string]cacheRecord{},
	}
	raw, err := os.ReadFile(statePath(p))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, fmt.Errorf("remote state: %w", err)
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
	return st, nil
}

func saveState(p workspace.Paths, st syncState) error {
	if err := os.MkdirAll(p.State(), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return workspace.AtomicWrite(statePath(p), append(raw, '\n'), 0600)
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
