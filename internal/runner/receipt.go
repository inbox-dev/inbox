package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var generatedSession = regexp.MustCompile(`(?s)<!-- inbox-session:start -->.*?<!-- inbox-session:end -->\n?`)

func sessionReceipt(text, task string, cfg settings.Config, meta workspace.Meta) string {
	fm, body := workspace.ReadDocument(text)
	head, reply := workspace.SplitAnswer(body)
	// Replace only our own block; same-named user sections are ordinary content.
	head = generatedSession.ReplaceAllString(head, "")
	if fmEngine, fmModel, fmEffort := receiptModelFields(cfg, meta); fmEngine != "" {
		fm["engine"] = fmEngine
		if fmModel != "" {
			fm["model"] = fmModel
		}
		fm["effort"] = fmEffort
	}
	model, effort := meta.ActiveModel, meta.ActiveEffort
	if model == "" {
		model = meta.Model
	}
	if effort == "" {
		effort = meta.Effort
	}
	clean := func(v string) string {
		return strings.Map(func(r rune) rune {
			if r < ' ' || r == '`' {
				return -1
			}
			return r
		}, v)
	}
	isRunning := fm["status"] == "running"
	section := "<!-- inbox-session:start -->\n## " + i18n.T(cfg.Language, "receipt.heading.session") + "\n\n"
	section += fmt.Sprintf("- %s: `%s` · `%s`", i18n.T(cfg.Language, "receipt.session.agent_model"), clean(meta.Engine), clean(model))
	if effort != "" {
		section += " · " + i18n.Tf(cfg.Language, "receipt.session.reasoning", clean(effort))
	}
	if meta.ServiceTier != "" {
		section += " · " + i18n.Tf(cfg.Language, "receipt.session.service", clean(meta.ServiceTier))
	}
	section += "\n"
	if quota := formatQuotaText(meta.Engine, meta.Quota, model, cfg.Language); quota != "" {
		section += "- " + i18n.Tf(cfg.Language, "receipt.session.quota", quota) + "\n"
	}
	if usage := formatUsageLine(meta.Usage, meta.ContextTokens, meta.Round, cfg.Language); usage != "" {
		section += "- " + i18n.Tf(cfg.Language, "receipt.session.usage", usage) + "\n"
	}
	if subtasks := formatSubtasksSection(task, cfg.Language); subtasks != "" {
		section += subtasks
	}
	section += "\n" + i18n.Tf(cfg.Language, "receipt.session.progress", workspace.ReceiptFileLink(filepath.Join(task, ".run", "progress.log"), task)) +
		" · " + i18n.Tf(cfg.Language, "receipt.session.conversation", workspace.ReceiptFileLink(filepath.Join(task, ".run", "chat.md"), task)) + "\n"
	if !isRunning && meta.SessionID != "" {
		section += "\n" + i18n.Tf(cfg.Language, "receipt.session.id", "`"+clean(meta.SessionID)+"`") + "\n"
		command := cfg.Engines[meta.Engine].Command
		if command == "" {
			command = meta.Engine
		}
		flag := map[string]string{"codex": "resume", "agy": "--conversation", "grok": "--session-id", "pi": "--session-id"}[meta.Engine]
		if project := cfg.Projects[meta.Project]; flag != "" && project != "" {
			quote := func(value string) string { return "'" + strings.ReplaceAll(clean(value), "'", "'\"'\"'") + "'" }
			section += "\n" + i18n.T(cfg.Language, "receipt.session.terminal_resume") + "\n\n```sh\ncd " + quote(project) + " && " + quote(command) + " " + flag + " " + quote(meta.SessionID) + "\n```\n"
		}
	}
	if fm["status"] != "closed" {
		if warning := sessionWarningLine(cfg, meta); warning != "" {
			section += "\n" + warning + "\n"
		}
	}
	section += "<!-- inbox-session:end -->\n"
	body = strings.TrimRight(head, "\n") + "\n\n" + section + "\n## " + i18n.T(cfg.Language, "receipt.heading.reply") + "\n"
	if reply != "" {
		body += reply + "\n"
	}
	return workspace.Document(fm, body)
}

// A handoff may precede final usage/quota events. Refresh only the generated
// session block after shutdown, retaining the user's current reply verbatim.
func refreshSessionReceipt(task string, cfg settings.Config, meta workspace.Meta) error {
	path := filepath.Join(task, "receipt.md")
	for attempt := 0; attempt < 4; attempt++ {
		before, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		next := sessionReceipt(string(before), task, cfg, meta)
		if next == string(before) {
			return nil
		}
		latest, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, latest) {
			continue
		}
		return workspace.AtomicWrite(path, []byte(next), 0644)
	}
	return fmt.Errorf("receipt changed while refreshing session metadata")
}

func formatTokenCount(n float64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", n/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.0fK", n/1_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", n/1_000)
	default:
		return fmt.Sprintf("%.0f", n)
	}
}

func usageNumber(values map[string]json.RawMessage, keys ...string) (float64, bool) {
	for _, k := range keys {
		var v float64
		if raw, ok := values[k]; ok && json.Unmarshal(raw, &v) == nil && v >= 0 {
			return v, true
		}
	}
	return 0, false
}

func usageText(raw json.RawMessage) string {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return ""
	}
	var parts []string
	if v, ok := usageNumber(values, "input_tokens"); ok {
		parts = append(parts, "input_tokens "+formatTokenCount(v))
	}
	if v, ok := usageNumber(values, "cache_read_tokens", "cached_input_tokens"); ok && v > 0 {
		parts = append(parts, "cache_read "+formatTokenCount(v))
	}
	if v, ok := usageNumber(values, "output_tokens"); ok {
		parts = append(parts, "output_tokens "+formatTokenCount(v))
	}
	if v, ok := usageNumber(values, "thinking_tokens"); ok && v > 0 {
		parts = append(parts, "thinking "+formatTokenCount(v))
	}
	if v, ok := usageNumber(values, "total_tokens"); ok {
		parts = append(parts, "total_tokens "+formatTokenCount(v))
	}
	return strings.Join(parts, " · ")
}

func formatUsageLine(raw json.RawMessage, contextTokens int64, round int, lang string) string {
	base := usageText(raw)
	var extra []string
	if contextTokens > 0 {
		extra = append(extra, i18n.Tf(lang, "receipt.session.context", formatTokenCount(float64(contextTokens))))
	}
	if round > 1 && (base != "" || contextTokens > 0) {
		extra = append(extra, i18n.Tf(lang, "receipt.session.round", round))
	}
	if base == "" {
		return strings.Join(extra, " · ")
	}
	if len(extra) == 0 {
		return base
	}
	return base + " ｜ " + strings.Join(extra, " · ")
}

func sessionWarningLine(cfg settings.Config, meta workspace.Meta) string {
	if meta.IsSubtask() || cfg.SessionWarning.Disabled {
		return ""
	}
	var reasons []string
	if thresh := cfg.EffectiveWarningContextTokens(); thresh > 0 && meta.ContextTokens >= thresh {
		reasons = append(reasons, i18n.Tf(cfg.Language, "receipt.session.warning.context", formatTokenCount(float64(meta.ContextTokens))))
	}
	if thresh := cfg.EffectiveWarningRounds(); thresh > 0 && meta.Round >= thresh {
		reasons = append(reasons, i18n.Tf(cfg.Language, "receipt.session.warning.rounds", meta.Round))
	}
	if thresh := cfg.EffectiveWarningCacheReadTokens(); thresh > 0 && len(meta.Usage) > 0 {
		var values map[string]json.RawMessage
		if json.Unmarshal(meta.Usage, &values) == nil {
			if cacheRead, ok := usageNumber(values, "cache_read_tokens", "cached_input_tokens"); ok && int64(cacheRead) >= thresh {
				reasons = append(reasons, i18n.Tf(cfg.Language, "receipt.session.warning.cache_read", formatTokenCount(cacheRead)))
			}
		}
	}
	if len(reasons) == 0 {
		return ""
	}
	sep := ", "
	if i18n.Normalize(cfg.Language) == "zh" {
		sep = "、"
	}
	return i18n.Tf(cfg.Language, "receipt.session.warning", strings.Join(reasons, sep))
}

func formatSubtasksSection(parentTaskDir, lang string) string {
	refs, err := workspace.ReadSubtasks(parentTaskDir)
	if err != nil || len(refs) == 0 {
		return ""
	}
	tasksDir := filepath.Dir(parentTaskDir)
	var links []string
	var sumIn, sumCache, sumOut float64
	hasUsage := false
	for _, ref := range refs {
		childDir := filepath.Join(tasksDir, ref.ID)
		receiptPath := filepath.Join(childDir, "receipt.md")
		status := "queued"
		if raw, rerr := os.ReadFile(receiptPath); rerr == nil {
			if st := workspace.Status(string(raw)); st != "" {
				status = st
			}
		}
		meta, _ := workspace.ReadMeta(childDir)
		if len(meta.Usage) > 0 {
			var values map[string]json.RawMessage
			if json.Unmarshal(meta.Usage, &values) == nil {
				if v, ok := usageNumber(values, "input_tokens"); ok {
					sumIn += v
					hasUsage = true
				}
				if v, ok := usageNumber(values, "cache_read_tokens", "cached_input_tokens"); ok {
					sumCache += v
					hasUsage = true
				}
				if v, ok := usageNumber(values, "output_tokens"); ok {
					sumOut += v
					hasUsage = true
				}
			}
		}
		model := meta.ActiveModel
		if model == "" {
			model = meta.Model
		}
		effort := meta.ActiveEffort
		if effort == "" {
			effort = meta.Effort
		}
		detail := status
		if model != "" && effort != "" {
			detail += " · " + model + "/" + effort
		} else if model != "" {
			detail += " · " + model
		}
		link := workspace.ReceiptFileLink(receiptPath, parentTaskDir)
		// Show the child task ID instead of generic "receipt.md" as link label.
		if idx := strings.Index(link, "]("); idx > 0 {
			link = "[" + ref.ID + link[idx:]
		}
		links = append(links, fmt.Sprintf("%s (`%s`)", link, detail))
	}
	var b strings.Builder
	b.WriteString("- " + i18n.Tf(lang, "receipt.session.subtasks", len(refs), strings.Join(links, " · ")) + "\n")
	if hasUsage {
		parts := []string{"input " + formatTokenCount(sumIn)}
		if sumCache > 0 {
			parts = append(parts, "cache "+formatTokenCount(sumCache))
		}
		parts = append(parts, "output "+formatTokenCount(sumOut))
		b.WriteString("- " + i18n.Tf(lang, "receipt.session.subtasks_usage", strings.Join(parts, " · ")) + "\n")
	}
	return b.String()
}

func formatQuotaText(engine string, raw json.RawMessage, model, lang string) string {
	if len(raw) == 0 {
		return ""
	}
	if engine == "agy" {
		if text := agyQuotaText(raw, model, lang); text != "" {
			return text
		}
	}
	return quotaText(raw, lang)
}

func quotaText(raw json.RawMessage, lang string) string {
	var snapshot struct {
		Primary   *quotaWindow `json:"primary"`
		Secondary *quotaWindow `json:"secondary"`
		Credits   struct {
			Unlimited bool            `json:"unlimited"`
			Balance   json.RawMessage `json:"balance"`
		} `json:"credits"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return ""
	}
	var parts []string
	for _, w := range []*quotaWindow{snapshot.Primary, snapshot.Secondary} {
		if w == nil || w.Used == nil || w.Minutes <= 0 {
			continue
		}
		label := fmt.Sprintf("%gmin", w.Minutes)
		if math.Mod(w.Minutes, 1440) == 0 {
			label = fmt.Sprintf("%gd", w.Minutes/1440)
		} else if math.Mod(w.Minutes, 60) == 0 {
			label = fmt.Sprintf("%gh", w.Minutes/60)
		}
		part := i18n.Tf(lang, "quota.remaining", label, fmt.Sprintf("%.0f%%", math.Max(0, math.Min(100, 100-*w.Used))))
		if w.Resets > 0 {
			part += " " + i18n.Tf(lang, "quota.reset", time.Unix(w.Resets, 0).Local().Format("01-02 15:04"))
		}
		parts = append(parts, part)
	}
	if snapshot.Credits.Unlimited {
		parts = append(parts, "credits ∞")
	} else if len(snapshot.Credits.Balance) > 0 {
		value := strings.Trim(string(snapshot.Credits.Balance), `"`)
		if n, err := strconv.ParseFloat(value, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
			parts = append(parts, fmt.Sprintf("credits %g", n))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ")
}

type quotaWindow struct {
	Used    *float64 `json:"used_percent"`
	Minutes float64  `json:"window_minutes"`
	Resets  int64    `json:"resets_at"`
}

// Native snapshots are accepted only from this session and this round.
func readRoundQuota(home string, meta workspace.Meta) (json.RawMessage, string, error) {
	start, err := time.Parse(time.RFC3339, meta.Started)
	if err != nil || meta.SessionID == "" {
		return nil, "", nil
	}
	var raw json.RawMessage
	var stamp string
	latest := start.Add(-time.Nanosecond)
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
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		scan := bufio.NewScanner(f)
		scan.Buffer(make([]byte, 4096), 8*1024*1024)
		for scan.Scan() {
			if !bytes.Contains(scan.Bytes(), []byte(`"rate_limits"`)) {
				continue
			}
			var event struct {
				Timestamp string `json:"timestamp"`
				Payload   struct {
					Type   string          `json:"type"`
					Limits json.RawMessage `json:"rate_limits"`
				} `json:"payload"`
			}
			if json.Unmarshal(scan.Bytes(), &event) != nil || event.Payload.Type != "token_count" || len(event.Payload.Limits) == 0 || string(event.Payload.Limits) == "null" {
				continue
			}
			t, err := time.Parse(time.RFC3339Nano, event.Timestamp)
			if err == nil && !t.Before(start) && !t.Before(latest) {
				raw = append(json.RawMessage(nil), event.Payload.Limits...)
				stamp = event.Timestamp
				latest = t
			}
		}
		return scan.Err()
	})
	return raw, stamp, err
}
