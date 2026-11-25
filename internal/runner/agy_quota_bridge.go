package runner

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func (s *Service) collectAgyQuota(task, roundID string, cfg settings.Config, result <-chan agyQuotaResult) {
	value, ok := <-result
	if !ok {
		return
	}
	if value.Err != nil {
		slog.Warn("agy quota probe failed", "task", filepath.Base(task), "round", roundID, "error", value.Err)
		return
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	meta, err := workspace.ReadMeta(task)
	if err != nil || meta.RoundID != roundID || meta.Engine != "agy" {
		return
	}
	meta.Quota, meta.QuotaAt = value.Quota, value.At
	if n := len(meta.Runs); n > 0 && meta.Runs[n-1].RoundID == roundID {
		meta.Runs[n-1].AgyQuota = value.Quota
		meta.Runs[n-1].QuotaAt = value.At
	}
	if err := workspace.WriteMeta(task, meta); err != nil {
		slog.Warn("agy quota save failed", "task", filepath.Base(task), "round", roundID, "error", err)
		return
	}
	slog.Info("agy quota snapshot", "task", filepath.Base(task), "round", roundID, "available", len(value.Left) > 0)
	// A published receipt is a single-write handoff. Later quota remains in
	// session metadata and can inform the next turn without touching the reply.
	if meta.HandedBack {
		return
	}
	current, err := os.ReadFile(filepath.Join(task, "receipt.md"))
	if err == nil && workspace.Status(string(current)) == "running" {
		if err := refreshSessionReceipt(task, cfg, meta); err != nil {
			slog.Warn("agy quota running receipt refresh failed", "task", filepath.Base(task), "error", err)
		}
	}
}
