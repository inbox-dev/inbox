package runner

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
)

func formatModelAlertBody(lang, root string, report ModelCheckReport) (requestBody, conclusion string) {
	isZH := strings.HasPrefix(strings.ToLower(lang), "zh")
	var b strings.Builder
	if isZH {
		b.WriteString("检测到引擎可用模型发生变动，请确认是否需要更新工作区配置：\n\n")
	} else {
		b.WriteString("Engine model availability changed. Review whether to update workspace settings:\n\n")
	}
	for _, e := range report.Engines {
		if len(e.Added) == 0 && len(e.Removed) == 0 && len(e.Invalid) == 0 {
			continue
		}
		writeEngineModelAlert(&b, e, isZH)
	}
	if isZH {
		b.WriteString("**如何处理**：直接在本条回复需要替换的旧/新模型名（例如：`把 <旧模型> 换成 <新模型>`），或运行 `inbox models replace <旧模型> <新模型>` 统一更新；如无需调整，回复 `关` 关闭即可。\n")
		req := fmt.Sprintf("引擎模型变动提醒（工作区：%s）。\n\n%s\n当用户回复确认替换模型时，请运行 `inbox --workspace %s models replace <old> <new>` 统一替换并核验结果。", root, b.String(), root)
		return req, b.String()
	}
	b.WriteString("**Next step**: Reply here with the replacement (e.g. `replace <old> with <new>`), or run `inbox models replace <old> <new>`; reply `close` to dismiss.\n")
	req := fmt.Sprintf("Model change alert (workspace: %s).\n\n%s\nWhen the user replies to switch models, run `inbox --workspace %s models replace <old> <new>` and verify.", root, b.String(), root)
	return req, b.String()
}

func writeEngineModelAlert(b *strings.Builder, e EngineModelReport, isZH bool) {
	b.WriteString("### " + e.Engine + "\n")
	if len(e.Invalid) > 0 {
		if isZH {
			b.WriteString("- **配置已失效（当前不在可用列表中）**：\n")
		} else {
			b.WriteString("- **Invalid configured models (missing from engine list)**:\n")
		}
		for _, inv := range e.Invalid {
			fmt.Fprintf(b, "  - `%s`（%s · `%s`）\n", inv.Model, inv.Source, inv.Field)
		}
	}
	if len(e.Added) > 0 {
		label := "Added"
		if isZH {
			label = "新增可用模型"
		}
		fmt.Fprintf(b, "- **%s**：`%s`\n", label, strings.Join(e.Added, "`, `"))
	}
	if len(e.Removed) > 0 {
		label := "Removed"
		if isZH {
			label = "已下线模型"
		}
		fmt.Fprintf(b, "- **%s**：`%s`\n", label, strings.Join(e.Removed, "`, `"))
	}
	b.WriteString("\n")
}

func (s *Service) maybeScheduleModelWatch(ctx context.Context, cfg settings.Config) {
	s.mu.Lock()
	if s.modelWatchBusy || (!s.lastModelWatch.IsZero() && time.Since(s.lastModelWatch) < modelWatchInterval) {
		s.mu.Unlock()
		return
	}
	s.modelWatchBusy = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.modelWatchBusy = false
			s.lastModelWatch = time.Now()
			s.mu.Unlock()
		}()
		if err := s.runModelWatchOnce(ctx, cfg, false); err != nil {
			slog.Warn("model watch failed", "error", err)
		}
	}()
}

func (s *Service) runModelWatchOnce(ctx context.Context, cfg settings.Config, force bool) error {
	snap, err := loadModelSnapshot(s.paths)
	if err != nil {
		return err
	}
	if !force && snap.CheckedAt != "" {
		if t, parseErr := time.Parse(time.RFC3339, snap.CheckedAt); parseErr == nil && time.Since(t) < modelWatchInterval {
			return nil
		}
	}
	report, err := CheckModels(ctx, s.paths, cfg, true)
	if err != nil || !report.HasChanges {
		return err
	}
	snap, err = loadModelSnapshot(s.paths)
	if err != nil {
		return err
	}
	if snap.AlertedDigest == report.Digest {
		return nil
	}
	if !report.hasListDiff() && report.InvalidDigest != "" && snap.AlertedInvalidDigest == report.InvalidDigest {
		return nil
	}
	id := fmt.Sprintf("model-update-%s-%s", time.Now().Format("20060102"), report.Digest[:6])
	reqBody, conclusion := formatModelAlertBody(cfg.Language, s.paths.Root, report)
	s.ioMu.Lock()
	_, createErr := s.createNeedsYouTask(cfg, id, reqBody, conclusion)
	s.ioMu.Unlock()
	if createErr != nil {
		return createErr
	}
	snap.AlertedDigest = report.Digest
	snap.AlertedInvalidDigest = report.InvalidDigest
	return saveModelSnapshot(s.paths, snap)
}
