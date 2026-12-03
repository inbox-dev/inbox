package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

type codexRoundMetrics struct {
	Quota         json.RawMessage
	QuotaAt       string
	ContextTokens int64
	ContextWindow int64
}

var codexRolloutPaths sync.Map // key: home + "\x00" + sessionID -> file path

func codexHomeDir() string {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home
	}
	userHome, _ := os.UserHomeDir()
	return filepath.Join(userHome, ".codex")
}

func applyCodexRoundMetrics(meta *workspace.Meta, m codexRoundMetrics) {
	if len(m.Quota) > 0 {
		meta.Quota, meta.QuotaAt = m.Quota, m.QuotaAt
	}
	if m.ContextWindow > 0 {
		meta.ContextWindow = m.ContextWindow
	}
	if m.ContextTokens > 0 {
		meta.ContextTokens = m.ContextTokens
	}
}

func readRoundCodexMetrics(home string, meta workspace.Meta) (codexRoundMetrics, error) {
	start, err := time.Parse(time.RFC3339, meta.Started)
	if err != nil || meta.SessionID == "" {
		return codexRoundMetrics{}, nil
	}
	cacheKey := home + "\x00" + meta.SessionID
	if cached, ok := codexRolloutPaths.Load(cacheKey); ok {
		path := cached.(string)
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
			return scanCodexRolloutFile(path, start)
		}
		codexRolloutPaths.Delete(cacheKey)
	}
	var matched string
	err = filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, d fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(d.Name(), meta.SessionID+".jsonl") {
			return nil
		}
		matched = path
		return fs.SkipAll
	})
	if err != nil || matched == "" {
		return codexRoundMetrics{}, err
	}
	codexRolloutPaths.Store(cacheKey, matched)
	return scanCodexRolloutFile(matched, start)
}

func scanCodexRolloutFile(path string, start time.Time) (codexRoundMetrics, error) {
	f, err := os.Open(path)
	if err != nil {
		return codexRoundMetrics{}, err
	}
	defer f.Close()
	var out codexRoundMetrics
	latestQuota := start.Add(-time.Nanosecond)
	latestCtx := start.Add(-time.Nanosecond)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 8*1024*1024)
	for scan.Scan() {
		if !bytes.Contains(scan.Bytes(), []byte(`"token_count"`)) {
			continue
		}
		var event struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type   string          `json:"type"`
				Limits json.RawMessage `json:"rate_limits"`
				Info   *struct {
					ModelContextWindow int64 `json:"model_context_window"`
					LastTokenUsage     *struct {
						InputTokens       int64 `json:"input_tokens"`
						CachedInputTokens int64 `json:"cached_input_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal(scan.Bytes(), &event) != nil || event.Payload.Type != "token_count" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, event.Timestamp)
		if err != nil || t.Before(start) {
			continue
		}
		if len(event.Payload.Limits) > 0 && string(event.Payload.Limits) != "null" && !t.Before(latestQuota) {
			out.Quota = append(json.RawMessage(nil), event.Payload.Limits...)
			out.QuotaAt = event.Timestamp
			latestQuota = t
		}
		if event.Payload.Info != nil && !t.Before(latestCtx) {
			if event.Payload.Info.ModelContextWindow > 0 {
				out.ContextWindow = event.Payload.Info.ModelContextWindow
			}
			if u := event.Payload.Info.LastTokenUsage; u != nil {
				ctxTokens := u.InputTokens
				if u.CachedInputTokens > ctxTokens {
					ctxTokens = u.CachedInputTokens
				}
				if ctxTokens > 0 {
					out.ContextTokens = ctxTokens
				}
			}
			latestCtx = t
		}
	}
	return out, scan.Err()
}
