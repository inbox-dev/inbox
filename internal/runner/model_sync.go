package runner

import (
	"fmt"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"path/filepath"
	"strings"
)

func resolveExecutorModel(cfg settings.Config, rawEngine, rawModel string) (string, string, error) {
	selection := strings.TrimSpace(rawEngine)
	if selection == "" {
		selection = cfg.DefaultExecutor
	}
	model := strings.TrimSpace(rawModel)
	if strings.Contains(model, "/") {
		parts := strings.SplitN(model, "/", 2)
		selection, model = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	if _, isExecutor := executors.Get(model); isExecutor {
		selection = model
		model = ""
	}
	engine, ok := cfg.Engines[selection]
	_, supported := executors.Get(selection)
	if !ok || !supported {
		return "", "", fmt.Errorf("unknown engine %q", selection)
	}
	if model == "" {
		model = engine.Model
	}
	return selection, model, nil
}

func receiptModelFields(cfg settings.Config, meta workspace.Meta) (string, string, string) {
	engine, model, err := resolveExecutorModel(cfg, meta.Engine, meta.Model)
	if err != nil {
		engine = strings.TrimSpace(meta.Engine)
		if engine == "" {
			engine = cfg.DefaultExecutor
		}
		model = strings.TrimSpace(meta.Model)
		if model == "" {
			model = cfg.Engines[engine].Model
		}
	}
	effort := strings.ToLower(strings.TrimSpace(meta.Effort))
	if effort == "" {
		effort = strings.ToLower(strings.TrimSpace(cfg.Engines[engine].ReasoningEffort))
	}
	return engine, model, effort
}

func (s *Service) syncTaskModel(cfg settings.Config, t workspace.Task, taskPath string, meta *workspace.Meta, receiptText string, active *process) (bool, error) {
	fm, _ := workspace.ReadDocument(receiptText)
	fmEngine := strings.TrimSpace(fm["engine"])
	fmModel := strings.TrimSpace(fm["model"])
	rawEffort, hasEffort := fm["effort"]
	fmEffort := strings.ToLower(strings.TrimSpace(rawEffort))
	if fmEngine == "" && fmModel == "" && !hasEffort {
		return false, nil
	}
	curEngine, curModel, curEffort := receiptModelFields(cfg, *meta)
	refEngine := meta.ReceiptEngine
	if refEngine == "" {
		refEngine = curEngine
	}
	refModel := meta.ReceiptModel
	if refModel == "" {
		refModel = curModel
	}
	engineChanged := fmEngine != "" && fmEngine != refEngine
	modelChanged := fmModel != "" && fmModel != refModel
	effortChanged := false
	if hasEffort {
		if meta.ReceiptEffort != "" {
			effortChanged = fmEffort != meta.ReceiptEffort
		} else if fmEffort != "" {
			effortChanged = fmEffort != curEffort
		}
	}
	if !engineChanged && !modelChanged && !effortChanged {
		return false, nil
	}
	receiptPath := filepath.Join(taskPath, "receipt.md")
	if !quiet(receiptPath, cfg.QuietSeconds) {
		return false, nil
	}
	targetEngine := fmEngine
	if !engineChanged {
		targetEngine = curEngine
	}
	targetModel := fmModel
	if engineChanged && !modelChanged {
		targetModel = ""
	}
	newEngine, newModel, err := resolveExecutorModel(cfg, targetEngine, targetModel)
	if err != nil {
		if active != nil {
			s.interrupt(t.ID)
		}
		return true, s.setStatus(taskPath, cfg, "needs-you", local(cfg.Language, "Invalid task model configuration: ", "任务模型配置无效：")+err.Error())
	}
	targetEffort := fmEffort
	if !effortChanged {
		if newEngine != curEngine {
			targetEffort = ""
		} else {
			targetEffort = curEffort
		}
	}
	newEffort := targetEffort
	if newEffort == "" {
		newEffort = strings.ToLower(strings.TrimSpace(cfg.Engines[newEngine].ReasoningEffort))
	}
	if adapter, ok := executors.Get(newEngine); ok {
		execCfg := cfg.Engines[newEngine].ExecutorConfig(cfg.Language)
		execCfg.Model = newModel
		execCfg.Effort = newEffort
		if err := adapter.ValidateConfig(execCfg); err != nil {
			if active != nil {
				s.interrupt(t.ID)
			}
			return true, s.setStatus(taskPath, cfg, "needs-you", local(cfg.Language, "Invalid task model configuration: ", "任务模型配置无效：")+err.Error())
		}
	}
	oldEngine, oldModel := curEngine, curModel
	meta.Engine = newEngine
	meta.Model = newModel
	meta.Effort = newEffort
	meta.ActiveModel = newModel
	meta.ActiveEffort = newEffort
	meta.ReceiptEngine = newEngine
	meta.ReceiptModel = newModel
	meta.ReceiptEffort = newEffort
	if newEngine == curEngine && newModel == curModel && newEffort == curEffort {
		if err := workspace.WriteMeta(taskPath, *meta); err != nil {
			return false, err
		}
		if err := refreshSessionReceipt(taskPath, cfg, *meta); err != nil {
			return false, err
		}
		return false, nil
	}
	if oldEngine != newEngine || (newEngine == "agy" && oldModel != newModel) {
		meta.SessionID = ""
	}
	if active != nil {
		if active.state != nil && active.state.answer != "" {
			if meta.Pending == "" {
				meta.Pending = active.state.answer
			}
		} else {
			meta.Queued = true
		}
		if err := workspace.WriteMeta(taskPath, *meta); err != nil {
			return false, err
		}
		s.interrupt(t.ID)
		slog.Info("task model switched during run", "task", t.ID, "engine", newEngine, "model", newModel, "effort", newEffort)
		detail := newModel
		if newEffort != "" {
			detail += " · effort: " + newEffort
		}
		return true, s.setStatus(taskPath, cfg, "running", local(cfg.Language,
			fmt.Sprintf("Switched to %s (%s); restarting current round.", newEngine, detail),
			fmt.Sprintf("已切换为 %s（%s），正在中断当前轮并重跑。", newEngine, detail)))
	}
	if err := workspace.WriteMeta(taskPath, *meta); err != nil {
		return false, err
	}
	if err := refreshSessionReceipt(taskPath, cfg, *meta); err != nil {
		return false, err
	}
	slog.Info("task model updated", "task", t.ID, "engine", newEngine, "model", newModel, "effort", newEffort)
	return false, nil
}
